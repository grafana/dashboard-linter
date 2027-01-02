package lint

import (
	"fmt"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/prometheus/prometheus/schema"
)

// Prefer the target's datasource over the dashboard default on mixed dashboards.
func multiSelectExpr(d Dashboard, p Panel, t Target) parser.Expr {
	if !strings.Contains(t.Expr, "$") && !strings.Contains(t.Expr, "[[") {
		return nil
	}
	if t.Datasource == nil {
		t.Datasource = p.Datasource
	}
	plugin, resolved := targetPlugin(d, t)
	if !resolved {
		// A classic reference can specify the plugin type without a UID.
		// GetDataSource requires a UID for the separate portability checks.
		ref, _ := t.Datasource.(map[string]any)
		plugin, _ = ref["type"].(string)
	}
	// Exported dashboards may reference a datasource input instead of a template.
	if plugin == "" && len(d.Inputs) > 0 {
		if ds, err := t.GetDataSource(); err == nil && strings.HasPrefix(ds.UID, "$") {
			name := getTemplateVariableName(ds.UID)
			for _, input := range d.Inputs {
				if input.Type == datasourceTemplateType && input.Name == name && input.PluginID != "" {
					plugin = input.PluginID
					break
				}
			}
		}
	}
	if plugin == "" {
		if !d.targetIsPrometheus(t) {
			return nil
		}
	} else if plugin != Prometheus {
		return nil
	}
	// target-promql-rule owns syntax errors.
	expr, err := parsePromQL(t.Expr, d.Templating.List)
	if err != nil {
		return nil
	}
	return expr
}

// Standard interpolation can expand a selection to a regex. Explicit formats
// such as ${region:raw} have their own semantics and are left to the author.
func multiSelectVariables(d Dashboard, value string) []*Template {
	var vars []*Template
	for _, match := range variableRegexp.FindAllStringSubmatch(value, -1) {
		name := match[1] + match[2] + match[3] // only one syntax matches
		if strings.Contains(name, ":") {
			continue
		}
		if v := getTemplate(d, name); v != nil && (v.Multi || v.IncludeAll) {
			vars = append(vars, v)
		}
	}
	return vars
}

func newTargetMultiSelectRule(config *ConfigurationFile) *TargetRuleFunc {
	return &TargetRuleFunc{
		name:        "target-multiselect-rule",
		description: "Checks that PromQL uses regex matchers for multi-select variables and variables with Include All.",
		fn: func(d Dashboard, p Panel, t Target) TargetRuleResults {
			var r TargetRuleResults
			expr := multiSelectExpr(d, p, t)
			if expr == nil {
				return r
			}
			for _, selector := range parser.ExtractSelectors(expr) {
				for _, m := range selector {
					var want labels.MatchType
					switch m.Type {
					case labels.MatchEqual:
						want = labels.MatchRegexp
					case labels.MatchNotEqual:
						want = labels.MatchNotRegexp
					default:
						continue
					}
					vars := multiSelectVariables(d, m.Value)
					if len(vars) == 0 {
						continue
					}
					// Keep the generic check when the dedicated rule has been excluded.
					if (m.Name == "job" || m.Name == "instance") &&
						d.targetIsPrometheus(t) && requiredMatcherConflict(selector, m.Name) == m &&
						!config.excluded("target-"+m.Name+"-rule", ResultContext{Dashboard: &d, Panel: &p, Target: &t}) {
						continue
					}
					r.AddError(d, p, t, fmt.Sprintf("PromQL matcher %s uses a variable that can expand to a regex. Use %s instead of %s.", m, want, m.Type))
				}
			}
			return r
		},
	}
}

func newTargetAllValueRule(config *ConfigurationFile) *TargetRuleFunc {
	return &TargetRuleFunc{
		name:        "target-all-value-rule",
		description: "Optionally warns when Include All enumerates every option in a PromQL matcher.",
		fn: func(d Dashboard, p Panel, t Target) TargetRuleResults {
			var r TargetRuleResults
			if !config.MultiSelect.WarnOnBlankAllValue {
				return r
			}
			expr := multiSelectExpr(d, p, t)
			if expr == nil {
				return r
			}
			seen := map[string]bool{}
			for _, selector := range parser.ExtractSelectors(expr) {
				for _, m := range selector {
					for _, v := range multiSelectVariables(d, m.Value) {
						if seen[v.Name] || !v.IncludeAll || strings.TrimSpace(v.AllValue) != "" {
							continue
						}
						seen[v.Name] = true
						if (v.Name == "job" || v.Name == "instance") && !config.excluded("template-"+v.Name+"-rule", ResultContext{Dashboard: &d}) {
							if ds := getTemplateDatasource(d); ds != nil && ds.Query == Prometheus {
								continue
							}
						}
						r.AddWarning(d, p, t, fmt.Sprintf("$%s has a blank allValue. Include All enumerates every option, which can make queries large. Keep enumeration if the options restrict the intended series.", v.Name))
					}
				}
			}
			return r
		},
	}
}

func newTargetSingleStatRule(entries []ConfigurationEntry) *TargetRuleFunc {
	return &TargetRuleFunc{
		name:        "target-single-stat-rule",
		description: "Optionally warns when a Stat panel expected to show one value may return multiple series.",
		fn: func(d Dashboard, p Panel, t Target) TargetRuleResults {
			var r TargetRuleResults
			if len(entries) == 0 || p.Type != panelTypeStat || t.Hide {
				return r
			}
			for _, entry := range entries {
				if entry.Panel == "" || !entry.IsMatch(ResultContext{Dashboard: &d, Panel: &p, Target: &t}) {
					continue
				}
				expr := multiSelectExpr(d, p, t)
				if expr == nil || seriesCountBound(expr, t.Instant == true && t.Range != true) != mayReturnMany {
					return r
				}
				for _, selector := range parser.ExtractSelectors(expr) {
					for _, m := range selector {
						if len(multiSelectVariables(d, m.Value)) > 0 {
							r.AddWarning(d, p, t, "may return multiple series for a multi-select variable. A Stat reducer can produce one value per series. Consider aggregating across series.")
							return r
						}
					}
				}
				break
			}
			return r
		},
	}
}

// An unlabelled result can be combined with another unlabelled result
// using "or" without adding a second series. A topk(1, ...) result can
// retain labels, so the same guarantee does not apply.
type seriesBound int

const (
	mayReturnMany seriesBound = iota
	atMostOne
	atMostOneUnlabelled
)

func seriesCountBound(expr parser.Expr, instantOnly bool) seriesBound {
	if expr.Type() == parser.ValueTypeScalar {
		return atMostOneUnlabelled
	}
	switch e := expr.(type) {
	case *parser.SubqueryExpr:
		// Subqueries evaluate across steps even within an instant query.
		return seriesCountBound(e.Expr, false)
	case *parser.UnaryExpr:
		return seriesCountBound(e.Expr, instantOnly)
	case *parser.ParenExpr:
		return seriesCountBound(e.Expr, instantOnly)
	case *parser.AggregateExpr:
		// count_values adds a label whose value can vary across range steps.
		if e.Op == parser.COUNT_VALUES {
			if instantOnly && seriesCountBound(e.Expr, true) != mayReturnMany {
				return atMostOne
			}
			return mayReturnMany
		}
		if e.Without || len(e.Grouping) > 0 {
			return seriesCountBound(e.Expr, instantOnly)
		}
		switch e.Op {
		case parser.LIMIT_RATIO:
			return seriesCountBound(e.Expr, instantOnly)
		case parser.TOPK, parser.BOTTOMK, parser.LIMITK:
			// Across range steps the winning series can change even with k=1.
			input := seriesCountBound(e.Expr, instantOnly)
			if n, ok := e.Param.(*parser.NumberLiteral); instantOnly && ok && n.Val == 1 && input == mayReturnMany {
				return atMostOne
			}
			return input
		}
		if reducesToOnePerGroup(e.Op) {
			return atMostOneUnlabelled
		}
	case *parser.BinaryExpr:
		left := seriesCountBound(e.LHS, instantOnly)
		// Set filters retain a subset of the left operand with its labels intact.
		if e.Op == parser.LAND || e.Op == parser.LUNLESS {
			return left
		}
		right := seriesCountBound(e.RHS, instantOnly)
		if left == atMostOneUnlabelled && right == atMostOneUnlabelled {
			return atMostOneUnlabelled
		}
		// With empty on(), an instant union returns the right side only
		// when the left is empty. Across steps both label sets may appear.
		match := e.VectorMatching
		fallback := instantOnly && match != nil && match.On && len(match.MatchingLabels) == 0
		if (e.Op != parser.LOR || fallback) && left != mayReturnMany && right != mayReturnMany {
			return atMostOne
		}
	case *parser.Call:
		switch e.Func.Name {
		case "vector":
			return atMostOneUnlabelled
		case "absent", "absent_over_time":
			return absentSeriesBound(e.Args[0])
		case "label_replace", "label_join":
			// These functions can add labels, but cannot add series.
			if seriesCountBound(e.Args[0], instantOnly) != mayReturnMany {
				return atMostOne
			}
		case "hour", "minute", "month", "year", "day_of_month", "day_of_week", "day_of_year", "days_in_month":
			if len(e.Args) == 0 { // Defaults to vector(time()).
				return atMostOneUnlabelled
			}
			return seriesCountBound(e.Args[0], instantOnly)
		case "histogram_quantile", "histogram_fraction":
			// Classic histograms collapse the bucket boundary label (le).
			buckets := e.Args[len(e.Args)-1]
			for {
				paren, ok := buckets.(*parser.ParenExpr)
				if !ok {
					break
				}
				buckets = paren.Expr
			}
			if agg, ok := buckets.(*parser.AggregateExpr); ok && !agg.Without && len(agg.Grouping) == 1 && agg.Grouping[0] == "le" && reducesToOnePerGroup(agg.Op) {
				return atMostOneUnlabelled
			}
			return seriesCountBound(buckets, instantOnly)
		case "sort", "sort_desc", "sort_by_label", "sort_by_label_desc", "abs", "ceil", "floor", "round", "clamp", "clamp_min", "clamp_max",
			"sqrt", "ln", "log2", "log10", "exp", "sgn", "deg", "rad", "acos", "acosh", "asin", "asinh", "atan", "atanh",
			"cos", "cosh", "sin", "sinh", "tan", "tanh", "timestamp", "histogram_avg", "histogram_count", "histogram_sum", "histogram_stddev", "histogram_stdvar":
			return seriesCountBound(e.Args[0], instantOnly)
		}
		// Per-series range functions preserve the input series bound.
		// The matrix is the second argument of quantile_over_time.
		for _, arg := range e.Args {
			if arg.Type() == parser.ValueTypeMatrix {
				return seriesCountBound(arg, false)
			}
		}
	}
	return mayReturnMany
}

// Prometheus derives absent labels only from equality matchers on a
// direct selector. Aggregates and other expressions produce no labels.
func absentSeriesBound(arg parser.Expr) seriesBound {
	for {
		switch e := arg.(type) {
		case *parser.ParenExpr:
			arg = e.Expr
		case *parser.MatrixSelector:
			arg = e.VectorSelector
		case *parser.VectorSelector:
			for _, m := range e.LabelMatchers {
				if m.Type == labels.MatchEqual && m.Value != "" && !schema.IsMetadataLabel(m.Name) {
					return atMostOne
				}
			}
			return atMostOneUnlabelled
		default:
			return atMostOneUnlabelled
		}
	}
}

// Ranking operators retain input labels and count_values adds a label.
// Only reducing aggregations guarantee one output per grouping key.
func reducesToOnePerGroup(op parser.ItemType) bool {
	switch op {
	case parser.SUM, parser.AVG, parser.MIN, parser.MAX, parser.COUNT, parser.GROUP, parser.STDDEV, parser.STDVAR, parser.QUANTILE:
		return true
	}
	return false
}
