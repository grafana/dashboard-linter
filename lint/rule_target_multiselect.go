package lint

import (
	"fmt"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

// Prefer the target's datasource over the dashboard default on mixed dashboards.
func multiSelectExpr(d Dashboard, p Panel, t Target) parser.Expr {
	if !strings.Contains(t.Expr, "$") && !strings.Contains(t.Expr, "[[") {
		return nil
	}
	if t.Datasource == nil {
		t.Datasource = p.Datasource
	}
	if plugin, ok := targetPlugin(d, t); ok {
		if plugin != Prometheus {
			return nil
		}
	} else if ds, err := t.GetDataSource(); err == nil && ds.Type != "" {
		if ds.Type != Prometheus {
			return nil
		}
	} else if !d.targetIsPrometheus(t) {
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
					if m.Type == labels.MatchEqual && referencesVariable(m.Value, m.Name) && (m.Name == "job" || m.Name == "instance") &&
						d.targetIsPrometheus(t) && checkForMatcher(selector, m.Name, labels.MatchRegexp, "$"+m.Name) != nil &&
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
				if expr == nil || singleSeries(expr) {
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

func singleSeries(expr parser.Expr) bool {
	return seriesCountBound(expr) != mayReturnMany
}

func seriesCountBound(expr parser.Expr) seriesBound {
	if expr.Type() == parser.ValueTypeScalar {
		return atMostOneUnlabelled
	}
	switch e := expr.(type) {
	case *parser.UnaryExpr:
		return seriesCountBound(e.Expr)
	case *parser.ParenExpr:
		return seriesCountBound(e.Expr)
	case *parser.AggregateExpr:
		if e.Without || len(e.Grouping) > 0 {
			return mayReturnMany
		}
		switch e.Op {
		case parser.TOPK, parser.BOTTOMK, parser.LIMITK:
			if n, ok := e.Param.(*parser.NumberLiteral); ok && n.Val == 1 {
				return atMostOne
			}
		case parser.SUM, parser.AVG, parser.MIN, parser.MAX, parser.COUNT, parser.GROUP, parser.STDDEV, parser.STDVAR, parser.QUANTILE:
			return atMostOneUnlabelled
		}
	case *parser.BinaryExpr:
		left, right := seriesCountBound(e.LHS), seriesCountBound(e.RHS)
		if left == atMostOneUnlabelled && right == atMostOneUnlabelled {
			return atMostOneUnlabelled
		}
		if e.Op != parser.LOR && left != mayReturnMany && right != mayReturnMany {
			return atMostOne
		}
	case *parser.Call:
		switch e.Func.Name {
		case "vector":
			return atMostOneUnlabelled
		case "absent", "absent_over_time":
			return atMostOne
		case "histogram_quantile":
			// Classic histograms collapse the bucket boundary label (le).
			buckets := e.Args[1]
			if agg, ok := buckets.(*parser.AggregateExpr); ok && !agg.Without && len(agg.Grouping) == 1 && agg.Grouping[0] == "le" && agg.Op == parser.SUM {
				return atMostOneUnlabelled
			}
			return seriesCountBound(buckets)
		case "sort", "sort_desc", "abs", "ceil", "floor", "round", "clamp", "clamp_min", "clamp_max",
			"sqrt", "ln", "log2", "log10", "exp", "sgn", "deg", "rad", "acos", "acosh", "asin", "asinh", "atan", "atanh",
			"cos", "cosh", "sin", "sinh", "tan", "tanh", "timestamp", "histogram_avg", "histogram_count", "histogram_sum", "histogram_stddev", "histogram_stdvar":
			return seriesCountBound(e.Args[0])
		}
	}
	return mayReturnMany
}
