package lint

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

type TestRule struct {
	Rule
	name string
}

func (r *TestRule) Description() string {
	return "Test Rule"
}

func (r *TestRule) Name() string {
	return r.name
}

func appendConfigExclude(t *testing.T, rule string, dashboard string, panel string, targetIdx string, config *ConfigurationFile) {
	t.Helper()

	entries := config.Exclusions[rule]
	if entries == nil {
		entries = &ConfigurationRuleEntries{}
	}

	if dashboard != "" || panel != "" || targetIdx != "" {
		entries.Entries = append(entries.Entries, ConfigurationEntry{
			Dashboard: dashboard,
			Panel:     panel,
			TargetIdx: targetIdx,
		})
	}
	config.Exclusions[rule] = entries
}

func appendConfigWarning(t *testing.T, rule string, dashboard string, panel string, targetIdx string, config *ConfigurationFile) {
	t.Helper()

	entries := config.Warnings[rule]
	if entries == nil {
		entries = &ConfigurationRuleEntries{}
	}

	if dashboard != "" || panel != "" || targetIdx != "" {
		entries.Entries = append(entries.Entries, ConfigurationEntry{
			Dashboard: dashboard,
			Panel:     panel,
			TargetIdx: targetIdx,
		})
	}
	config.Warnings[rule] = entries
}

func newResultContext(rule string, dashboard string, panel string, targetIdx string, result Severity) ResultContext {
	ret := ResultContext{
		Result: newRuleResults(Result{Severity: result, Message: "foo"}),
	}
	if rule != "" {
		ret.Rule = &TestRule{name: rule}
	}
	if dashboard != "" {
		ret.Dashboard = &Dashboard{Title: dashboard}
	}
	if panel != "" {
		ret.Panel = &Panel{Title: panel}
	}
	if targetIdx != "" {
		idx, err := strconv.Atoi(targetIdx)
		if err == nil {
			ret.Target = &Target{Idx: idx}
		}
	}
	return ret
}

func newRuleResults(r Result) RuleResults {
	return RuleResults{Results: []FixableResult{{Result: r}}}
}

func TestResultSet(t *testing.T) {
	t.Run("MaximumSeverity", func(t *testing.T) {
		r := ResultSet{
			results: []ResultContext{
				{Result: newRuleResults(Result{Severity: Success})},
				{Result: newRuleResults(Result{Severity: Warning})},
				{Result: newRuleResults(Result{Severity: Error})},
			},
		}

		require.Equal(t, r.MaximumSeverity(), Error)
	})

	t.Run("MaximumSeverity ignores fixed results", func(t *testing.T) {
		r := ResultSet{
			results: []ResultContext{
				{Result: newRuleResults(Result{Severity: Warning})},
				{Result: newRuleResults(Result{Severity: Fixed})},
			},
		}

		require.Equal(t, Warning, r.MaximumSeverity())
	})

	t.Run("ByRule", func(t *testing.T) {
		r := ResultSet{
			results: []ResultContext{
				newResultContext("rule1", "", "", "", Success),
				newResultContext("rule2", "", "", "", Success),
			},
		}

		byRule := r.ByRule()

		require.Len(t, byRule, 2)
		require.Contains(t, byRule, "rule1")
		require.Contains(t, byRule, "rule2")
		require.Len(t, byRule["rule1"], 1)
		require.Len(t, byRule["rule2"], 1)
	})

	t.Run("Honors Configuration given config present before results added", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "", "", "", c)

		r := ResultSet{}
		r.Configure(c)
		r.AddResult(newResultContext("rule1", "", "", "", Error))

		require.Equal(t, Exclude, r.MaximumSeverity())
		require.Equal(t, Exclude, r.ByRule()["rule1"][0].Result.Results[0].Severity)
	})

	t.Run("Honors Configuration given config added after results added", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "", "", "", c)

		r := ResultSet{}
		r.AddResult(newResultContext("rule1", "", "", "", Error))
		r.Configure(c)

		require.Equal(t, Exclude, r.MaximumSeverity())
		require.Equal(t, Exclude, r.ByRule()["rule1"][0].Result.Results[0].Severity)
	})
}

// lintJSON lints all inputs in one ResultSet, and returns the dashboards in the same order.
func lintJSON(t *testing.T, inputs ...string) (*ResultSet, []Dashboard) {
	t.Helper()
	dashboards := make([]Dashboard, len(inputs))
	for i, input := range inputs {
		var err error
		dashboards[i], err = NewDashboard([]byte(input))
		require.NoError(t, err)
	}
	rules := NewRuleSet()
	results, err := rules.Lint(dashboards)
	require.NoError(t, err)
	return results, dashboards
}

// uneditableSeverities returns the severity of uneditable-dashboard for each linted dashboard.
func uneditableSeverities(rs *ResultSet) []Severity {
	var severities []Severity
	for _, rc := range rs.ByRule()["uneditable-dashboard"] {
		severities = append(severities, rc.Result.Results[0].Severity)
	}
	return severities
}

func TestAutoFixMultipleDashboards(t *testing.T) {
	// The titles are the same, so they can't be used to tell the dashboards apart.
	const (
		noVariables    = `{"title":"Same"}`
		customVariable = `{"title":"Same","templating":{"list":[{"type":"custom","refresh":1}]}}`
		fixable        = `{"title":"Same","editable":true,"templating":{"list":[{"type":"query","query":"up","refresh":1}]}}`
		fixed          = `{"title":"Same","editable":false,"templating":{"list":[{"type":"query","query":"up","refresh":2}]}}`
	)

	t.Run("AutoFixJSON", func(t *testing.T) {
		results, dashboards := lintJSON(t, noVariables, customVariable, fixable, fixable)

		for _, d := range dashboards[:2] {
			got, err := results.AutoFixJSON(d)
			require.NoError(t, err)
			require.Nil(t, got)
		}
		require.Equal(t, []Severity{Success, Success, Error, Error}, uneditableSeverities(results))

		got, err := results.AutoFixJSON(dashboards[2])
		require.NoError(t, err)
		require.JSONEq(t, fixed, string(got))
		require.Equal(t, []Severity{Success, Success, Fixed, Error}, uneditableSeverities(results))
	})

	t.Run("AutoFix", func(t *testing.T) {
		results, dashboards := lintJSON(t, noVariables, customVariable, fixable, fixable)

		require.Equal(t, 0, results.AutoFix(&dashboards[0]))
		require.Equal(t, 0, results.AutoFix(&dashboards[1]))
		require.Equal(t, 1, dashboards[1].Templating.List[0].Refresh)

		require.Equal(t, 2, results.AutoFix(&dashboards[2]))
		require.False(t, dashboards[2].Editable)
		require.Equal(t, 2, dashboards[2].Templating.List[0].Refresh)
		require.Equal(t, []Severity{Success, Success, Fixed, Error}, uneditableSeverities(results))
	})
}

func TestAutoFixJSON(t *testing.T) {
	t.Run("same dashboard linted twice", func(t *testing.T) {
		d, err := NewDashboard([]byte(`{"editable":true}`))
		require.NoError(t, err)
		rules := NewRuleSet()
		results, err := rules.Lint([]Dashboard{d, d})
		require.NoError(t, err)

		got, err := results.AutoFixJSON(d)

		require.NoError(t, err)
		require.JSONEq(t, `{"editable":false}`, string(got))
	})

	t.Run("caller reuses its buffer", func(t *testing.T) {
		buf := []byte(`{"editable":true}`)
		d, err := NewDashboard(buf)
		require.NoError(t, err)
		clear(buf)
		rules := NewRuleSet()
		results, err := rules.Lint([]Dashboard{d})
		require.NoError(t, err)

		got, err := results.AutoFixJSON(d)

		require.NoError(t, err)
		require.JSONEq(t, `{"editable":false}`, string(got))
	})

	t.Run("v2 panels with the same id", func(t *testing.T) {
		const input = `{"apiVersion":"dashboard.grafana.app/v2","spec":{"editable":%t,"elements":{
			"a":{"kind":"Panel","spec":{"id":1,"title":"a"}},
			"b":{"kind":"Panel","spec":{"id":1,"title":"b"}},
			"c":{"kind":"Panel","spec":{"id":1,"title":"c"}}}}}`
		results, dashboards := lintJSON(t, fmt.Sprintf(input, true))

		// Repeated because the result must not depend on map iteration order.
		for range 20 {
			got, err := results.AutoFixJSON(dashboards[0])
			require.NoError(t, err)
			require.JSONEq(t, fmt.Sprintf(input, false), string(got))
		}
	})

	t.Run("dashboard not created by NewDashboard", func(t *testing.T) {
		d := Dashboard{Editable: true}
		results := &ResultSet{}
		NewUneditableRule().Lint(d, results)

		got, err := results.AutoFixJSON(d)

		require.ErrorContains(t, err, "dashboard was not created by NewDashboard")
		require.Nil(t, got)
	})
}

func TestAutoFixJSONUnsupportedFix(t *testing.T) {
	for _, tc := range []struct {
		name string
		fix  func(*Dashboard)
	}{
		{name: "changes title", fix: func(d *Dashboard) { d.Title = "y" }},
		{name: "changes title and editable", fix: func(d *Dashboard) { d.Title, d.Editable = "y", false }},
		{name: "removes variable", fix: func(d *Dashboard) { d.Templating.List = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := NewDashboard([]byte(`{"title":"x","editable":true,"templating":{"list":[{"type":"custom"}]}}`))
			require.NoError(t, err)
			rule := NewDashboardRuleFunc("custom-rule", "", func(d Dashboard) DashboardRuleResults {
				r := DashboardRuleResults{}
				r.AddFixableError(d, "", tc.fix)
				return r
			})
			results := &ResultSet{}
			rule.Lint(d, results)

			got, err := results.AutoFixJSON(d)

			require.ErrorContains(t, err, "could not apply all fixes")
			require.Nil(t, got)
			require.Equal(t, Error, results.MaximumSeverity())
		})
	}
}

func TestAutoFixJSONInvalidInput(t *testing.T) {
	const v2 = `{"apiVersion":"dashboard.grafana.app/v2","spec":{"editable":true,"variables":[{"kind":"QueryVariable",%s}]}}`

	for _, tc := range []struct {
		name  string
		input string
		err   string
	}{
		{
			name:  "duplicate key",
			input: `{"editable":true,"editable":true}`,
			err:   "not writing fixes: check the dashboard for duplicate keys or invalid UTF-8",
		},
		{
			name:  "invalid UTF-8 in a replaced value",
			input: fmt.Sprintf(v2, "\"spec\":{\"refresh\":\"\xff\"}"),
			err:   "not writing fixes: check the dashboard for duplicate keys or invalid UTF-8",
		},
		{
			name:  "v2 keys that differ only in case",
			input: fmt.Sprintf(v2, `"spec":{"refresh":"onTimeRangeChanged","Refresh":"never"}`),
			err:   "could not apply all fixes",
		},
		{
			name:  "v2 variable without spec",
			input: fmt.Sprintf(v2, `"Spec":{"name":"job"}`),
			err:   "invalid dashboard path",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results, dashboards := lintJSON(t, tc.input)

			got, err := results.AutoFixJSON(dashboards[0])

			require.ErrorContains(t, err, tc.err)
			require.Nil(t, got)
			require.Equal(t, []Severity{Error}, uneditableSeverities(results))
		})
	}
}

func TestDashboardKeysAreCaseSensitive(t *testing.T) {
	const classic = `{"title":"x","Title":"y","editable":false,"Editable":true,
		"templating":{"list":[{"type":"custom","Type":"query","query":"up","refresh":1}]}}`

	for _, tc := range []struct {
		name  string
		input string
	}{
		{name: "classic", input: classic},
		{name: "wrapped in spec", input: `{"spec":` + classic + `}`},
		{name: "v2", input: `{"apiVersion":"dashboard.grafana.app/v2","spec":{"title":"x","Title":"y","Editable":true}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results, dashboards := lintJSON(t, tc.input)

			require.Equal(t, "x", dashboards[0].Title)
			require.Equal(t, 0, results.AutoFix(&dashboards[0]))
		})
	}
}

func TestConfiguration(t *testing.T) {
	t.Run("Warnings keep passing results", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigWarning(t, "rule1", "", "", "", c)

		rc := c.Apply(newResultContext("rule1", "", "", "", Success))

		require.Equal(t, Quiet, rc.Result.Results[0].Severity)
	})

	t.Run("Excludes Rule", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "", "", "", c)

		r1 := newResultContext("rule1", "", "", "", Error)
		r2 := newResultContext("rule2", "", "", "", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Exclude, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	t.Run("Warns Rule", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigWarning(t, "rule1", "", "", "", c)

		r1 := newResultContext("rule1", "", "", "", Error)
		r2 := newResultContext("rule2", "", "", "", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Warning, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	t.Run("Excludes More Specific Config", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "", "", "", c)
		appendConfigExclude(t, "rule1", "dash1", "", "", c)

		r1 := newResultContext("rule1", "dash1", "foo", "0", Error)
		r2 := newResultContext("rule1", "dash2", "bar", "0", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Exclude, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	t.Run("Excludes multiple entries for the same rule", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "dash1", "", "", c)
		appendConfigExclude(t, "rule1", "dash2", "", "", c)

		r1 := newResultContext("rule1", "dash1", "", "", Error)
		r2 := newResultContext("rule1", "dash2", "", "", Error)
		r3 := newResultContext("rule1", "dash3", "", "", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Exclude, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Exclude, rc2.Result.Results[0].Severity)

		rc3 := c.Apply(r3)
		require.Equal(t, Error, rc3.Result.Results[0].Severity)
	})

	t.Run("Excludes all when rule defined but entries empty", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "", "", "", c)

		r1 := newResultContext("rule1", "dash1", "panel1", "0", Error)
		r2 := newResultContext("rule1", "dash1", "panel1", "1", Error)

		rs := []ResultContext{r1, r2}
		for _, r := range rs {
			rc := c.Apply(r)
			require.Equal(t, Exclude, rc.Result.Results[0].Severity)
		}
	})

	// Dashboards
	t.Run("Excludes Dashboard", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "dash1", "", "", c)

		r1 := newResultContext("rule1", "dash1", "", "", Error)
		r2 := newResultContext("rule1", "dash2", "", "", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Exclude, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	t.Run("Warns Dashboard", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigWarning(t, "rule1", "dash1", "", "", c)

		r1 := newResultContext("rule1", "dash1", "", "", Error)
		r2 := newResultContext("rule1", "dash2", "", "", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Warning, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	// Panels
	t.Run("Excludes Panels", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "dash1", "panel1", "", c)

		r1 := newResultContext("rule1", "dash1", "panel1", "", Error)
		r2 := newResultContext("rule1", "dash1", "panel2", "", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Exclude, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	t.Run("Warns Panels", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigWarning(t, "rule1", "dash1", "panel1", "", c)

		r1 := newResultContext("rule1", "dash1", "panel1", "", Error)
		r2 := newResultContext("rule1", "dash1", "panel2", "", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Warning, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	// Targets
	t.Run("Excludes Targets", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigExclude(t, "rule1", "dash1", "panel1", "0", c)

		r1 := newResultContext("rule1", "dash1", "panel1", "0", Error)
		r2 := newResultContext("rule1", "dash1", "panel1", "1", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Exclude, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})

	t.Run("Warns Targets", func(t *testing.T) {
		c := NewConfigurationFile()
		appendConfigWarning(t, "rule1", "dash1", "panel1", "0", c)

		r1 := newResultContext("rule1", "dash1", "panel1", "0", Error)
		r2 := newResultContext("rule1", "dash1", "panel1", "1", Error)

		rc1 := c.Apply(r1)
		require.Equal(t, Warning, rc1.Result.Results[0].Severity)

		rc2 := c.Apply(r2)
		require.Equal(t, Error, rc2.Result.Results[0].Severity)
	})
}
