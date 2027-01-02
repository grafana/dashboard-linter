package lint

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"reflect"
	"sort"

	dashv2 "github.com/grafana/grafana/apps/dashboard/pkg/apis/dashboard/v2"
	"github.com/grafana/jsonparser"
)

var ResultSuccess = Result{
	Severity: Success,
	Message:  "OK",
}

type Result struct {
	Severity Severity
	Message  string
}

type FixableResult struct {
	Result
	Fix func(*Dashboard) // if nil, it cannot be fixed
}

type RuleResults struct {
	Results []FixableResult
}

type TargetResult struct {
	Result
	Fix func(Dashboard, Panel, *Target)
}

type TargetRuleResults struct {
	Results []TargetResult
}

func (r *TargetRuleResults) AddError(d Dashboard, p Panel, t Target, message string) {
	r.add(d, p, t, Error, message)
}

func (r *TargetRuleResults) AddWarning(d Dashboard, p Panel, t Target, message string) {
	r.add(d, p, t, Warning, message)
}

func (r *TargetRuleResults) add(d Dashboard, p Panel, t Target, severity Severity, message string) {
	r.Results = append(r.Results, TargetResult{
		Result: Result{
			Severity: severity,
			Message:  fmt.Sprintf("Dashboard '%s', panel '%s', target idx '%d' %s", d.Title, p.Title, t.Idx, message),
		},
	})
}

type PanelResult struct {
	Result
	Fix func(Dashboard, *Panel)
}

type PanelRuleResults struct {
	Results []PanelResult
}

func (r *PanelRuleResults) AddError(d Dashboard, p Panel, message string) {
	msg := fmt.Sprintf("Dashboard '%s', panel '%s' %s", d.Title, p.Title, message)
	if p.Title == "" {
		msg = fmt.Sprintf("Dashboard '%s', panel with id '%d' %s", d.Title, p.Id, message)
	}

	r.Results = append(r.Results, PanelResult{
		Result: Result{
			Severity: Error,
			Message:  msg,
		},
	})
}

type DashboardResult struct {
	Result
	Fix func(*Dashboard)
}

type DashboardRuleResults struct {
	Results []DashboardResult
}

func dashboardMessage(d Dashboard, message string) string {
	return fmt.Sprintf("Dashboard '%s' %s", d.Title, message)
}

func (r *DashboardRuleResults) AddError(d Dashboard, message string) {
	r.Results = append(r.Results, DashboardResult{
		Result: Result{
			Severity: Error,
			Message:  dashboardMessage(d, message),
		},
	})
}

func (r *DashboardRuleResults) AddFixableError(d Dashboard, message string, fix func(*Dashboard)) {
	r.Results = append(r.Results, DashboardResult{
		Result: Result{
			Severity: Error,
			Message:  dashboardMessage(d, message),
		},
		Fix: fix,
	})
}

func (r *DashboardRuleResults) AddWarning(d Dashboard, message string) {
	r.Results = append(r.Results, DashboardResult{
		Result: Result{
			Severity: Warning,
			Message:  dashboardMessage(d, message),
		},
	})
}

// ResultContext is used by ResultSet to keep all the state data about a lint execution and it's results.
type ResultContext struct {
	Result    RuleResults
	Rule      Rule
	Dashboard *Dashboard
	Panel     *Panel
	Target    *Target
}

func (r Result) TtyPrint() {
	var Reset = "\033[0m"
	var Red = "\033[31m"
	var Green = "\033[32m"
	var Yellow = "\033[33m"
	var Orange = "\033[38;5;208m"
	var sym string
	switch s := r.Severity; s {
	case Success:
		sym = Green + "✔️" + Reset
	case Fixed:
		sym = Orange + "🛠️ (fixed)" + Reset
	case Exclude:
		sym = "➖"
	case Warning:
		sym = Yellow + "⚠️" + Reset
	case Error:
		sym = Red + "❌" + Reset
	case Quiet:
		return
	}

	_, _ = fmt.Fprintf(os.Stdout, "[%s] %s\n", sym, r.Message)
}

type ResultSet struct {
	results []ResultContext
	config  *ConfigurationFile
}

// Configure adds, and applies the provided configuration to all results currently in the ResultSet
func (rs *ResultSet) Configure(c *ConfigurationFile) {
	rs.config = c
	for i := range rs.results {
		rs.results[i] = rs.config.Apply(rs.results[i])
	}
}

// AddResult adds a result to the ResultSet, applying the current configuration if set
func (rs *ResultSet) AddResult(r ResultContext) {
	if rs.config != nil {
		r = rs.config.Apply(r)
	}
	rs.results = append(rs.results, r)
}

func (rs *ResultSet) MaximumSeverity() Severity {
	retVal := Success
	for _, res := range rs.results {
		for _, r := range res.Result.Results {
			if r.Severity != Fixed {
				retVal = max(retVal, r.Severity)
			}
		}
	}
	return retVal
}

func (rs *ResultSet) ByRule() map[string][]ResultContext {
	ret := make(map[string][]ResultContext)
	for _, res := range rs.results {
		ret[res.Rule.Name()] = append(ret[res.Rule.Name()], res)
	}
	for _, rule := range ret {
		sort.SliceStable(rule, func(i, j int) bool {
			return rule[i].Dashboard.Title < rule[j].Dashboard.Title
		})
	}
	return ret
}

func (rs *ResultSet) ReportByRule() {
	byRule := rs.ByRule()
	rules := make([]string, 0, len(byRule))
	for r := range byRule {
		rules = append(rules, r)
	}
	sort.Strings(rules)

	for _, rule := range rules {
		_, _ = fmt.Fprintln(os.Stdout, byRule[rule][0].Rule.Description())
		for _, rr := range byRule[rule] {
			for _, r := range rr.Result.Results {
				if r.Severity == Exclude && !rs.config.Verbose {
					continue
				}
				r.TtyPrint()
			}
		}
	}
}

// fixes returns the results that can be fixed in d. Dashboards that were not created by
// NewDashboard have no identity, so they share the fixes of all such dashboards.
func (rs *ResultSet) fixes(d Dashboard) []*FixableResult {
	var fixes []*FixableResult
	for _, rc := range rs.results {
		if rc.Dashboard != nil && rc.Dashboard.source != d.source {
			continue
		}
		for i := range rc.Result.Results {
			if r := &rc.Result.Results[i]; r.Fix != nil && r.Severity != Exclude {
				fixes = append(fixes, r)
			}
		}
	}
	return fixes
}

// AutoFix applies the fixes found for d, and returns how many were applied.
// d must be the linted dashboard or a copy of it, not one parsed again from the same JSON.
func (rs *ResultSet) AutoFix(d *Dashboard) int {
	fixes := rs.fixes(*d)
	for _, r := range fixes {
		r.Fix(d)
		r.Severity = Fixed
	}
	return len(fixes)
}

// AutoFixJSON applies built-in fixes to the JSON that d was created from, returning nil if there is nothing to fix.
// Dashboard only models fields needed for linting, so re-encoding it would lose other fields.
func (rs *ResultSet) AutoFixJSON(d Dashboard) ([]byte, error) {
	fixes := rs.fixes(d)
	if len(fixes) == 0 {
		return nil, nil
	}
	if d.source == nil {
		return nil, fmt.Errorf("not writing fixes: dashboard was not created by NewDashboard")
	}
	data := bytes.Clone(*d.source) // jsonparser.Set can write to its input.
	if !jsontext.Value(data).IsValid() {
		return nil, fmt.Errorf("not writing fixes: check the dashboard for duplicate keys or invalid UTF-8")
	}
	original, err := parseDashboard(data)
	if err != nil {
		return nil, err
	}
	fixed, err := parseDashboard(data)
	if err != nil {
		return nil, err
	}
	for _, r := range fixes {
		r.Fix(&fixed)
	}

	var root []string
	if original.Spec != nil {
		root = []string{"spec"}
	}
	set := func(value any, path ...string) error {
		path = append(root, path...)
		// Set can create missing ancestors. Only a missing refresh field is expected.
		check := path
		if path[len(path)-1] == "refresh" {
			check = path[:len(path)-1]
		}
		if _, kind, _, err := jsonparser.Get(data, check...); err != nil || kind == jsonparser.Null {
			return fmt.Errorf("not writing fixes: invalid dashboard path %v", check)
		}
		b, err := json.Marshal(value)
		if err != nil {
			return err
		}
		data, err = jsonparser.Set(data, b, path...)
		return err
	}
	if fixed.Editable != original.Editable {
		if err := set(fixed.Editable, "editable"); err != nil {
			return nil, err
		}
	}
	for i, t := range original.Templating.List[:min(len(original.Templating.List), len(fixed.Templating.List))] {
		refresh := fixed.Templating.List[i].Refresh
		if refresh == t.Refresh {
			continue
		}
		var err error
		if original.Spec != nil && isV2APIVersion(original.APIVersion) {
			// The built-in rule only sets 2. Any other value fails the check below.
			err = set(dashv2.DashboardVariableRefreshOnTimeRangeChanged, "variables", fmt.Sprintf("[%d]", t.v2Index), "spec", "refresh")
		} else {
			err = set(refresh, "templating", "list", fmt.Sprintf("[%d]", i), "refresh")
		}
		if err != nil {
			return nil, err
		}
	}

	// Fixes can change fields that are not written above, and the generated v2 types still
	// match names case-insensitively, so check that the result reads back as the fixed dashboard.
	written, err := parseDashboard(data)
	if err != nil {
		return nil, fmt.Errorf("not writing fixes: %w", err)
	}
	written.Spec = fixed.Spec // Raw JSON, expected to differ.
	if !reflect.DeepEqual(written, fixed) {
		return nil, fmt.Errorf("not writing fixes: could not apply all fixes to the dashboard JSON")
	}
	for _, r := range fixes {
		r.Severity = Fixed
	}
	return data, nil
}
