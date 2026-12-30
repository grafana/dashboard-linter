package lint

import (
	"fmt"
	"slices"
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
				{Result: newRuleResults(Result{Severity: Fixed})},
			},
		}

		require.Equal(t, Warning, r.MaximumSeverity())
		r.AddResult(ResultContext{Result: newRuleResults(Result{Severity: Error})})
		require.Equal(t, Error, r.MaximumSeverity())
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

func TestAutoFixMultipleDashboards(t *testing.T) {
	const (
		empty  = `{"title":"Same"}`
		custom = `{"title":"Same","templating":{"list":[{"type":"custom","refresh":1}]}}`
		query  = `{"title":"Same","editable":true,"templating":{"list":[{"type":"query","query":"up","refresh":1}]}}`
		fixed  = `{"title":"Same","editable":false,"templating":{"list":[{"type":"query","query":"up","refresh":2}]}}`
	)
	inputs := []string{empty, query, custom, query}

	results, dashboards := lintJSON(t, inputs...)
	for i, d := range dashboards {
		got, err := results.AutoFixJSON(d)
		require.NoError(t, err)
		if inputs[i] == query {
			require.JSONEq(t, fixed, string(got))
		} else {
			require.Nil(t, got)
		}
		// Only the dashboards handled so far may be reported as fixed.
		for _, rc := range results.ByRule()["uneditable-dashboard"] {
			handled := slices.ContainsFunc(dashboards[:i+1], func(d Dashboard) bool { return d.source == rc.Dashboard.source })
			require.Equal(t, handled && rc.Dashboard.Editable, rc.Result.Results[0].Severity == Fixed)
		}
	}

	results, dashboards = lintJSON(t, inputs...)
	for i := range dashboards {
		want := 0
		if inputs[i] == query {
			want = 2
		}
		require.Equal(t, want, results.AutoFix(&dashboards[i]))
	}
	require.Equal(t, 1, dashboards[2].Templating.List[0].Refresh)
}

func TestAutoFixJSONRejectsAmbiguousInput(t *testing.T) {
	const v2 = `{"apiVersion":"dashboard.grafana.app/v2","spec":{"editable":true,"variables":[{"kind":"QueryVariable",%s}]}}`
	const invalid = "not writing fixes: check the dashboard for duplicate keys or invalid UTF-8"
	for input, want := range map[string]string{
		`{"editable":true,"editable":true}`:                                          invalid,
		fmt.Sprintf(v2, "\"spec\":{\"refresh\":\"\xff\"}"):                           invalid,
		fmt.Sprintf(v2, `"spec":{"refresh":"onTimeRangeChanged","Refresh":"never"}`): "could not apply all fixes",
		fmt.Sprintf(v2, `"Spec":{"name":"job"}`):                                     "invalid dashboard path",
	} {
		results, dashboards := lintJSON(t, input)
		for range 2 { // A failed fix must not change the results, so retrying fails the same way.
			fixed, err := results.AutoFixJSON(dashboards[0])
			require.ErrorContains(t, err, want)
			require.Nil(t, fixed)
			require.Equal(t, Error, results.ByRule()["uneditable-dashboard"][0].Result.Results[0].Severity)
		}
	}
}

func TestAutoFixJSONSameDashboardTwice(t *testing.T) {
	// Panels sharing an id must not make the result depend on map order.
	const input = `{"apiVersion":"dashboard.grafana.app/v2","spec":{"editable":%t,"elements":{
		"a":{"kind":"Panel","spec":{"id":1,"title":"a"}},
		"b":{"kind":"Panel","spec":{"id":1,"title":"b"}},
		"c":{"kind":"Panel","spec":{"id":1,"title":"c"}}}}}`
	buf := fmt.Appendf(nil, input, true)
	d, err := NewDashboard(buf)
	require.NoError(t, err)
	clear(buf) // The caller may reuse its buffer.
	rules := NewRuleSet()
	results, err := rules.Lint([]Dashboard{d, d})
	require.NoError(t, err)
	for range 20 {
		fixed, err := results.AutoFixJSON(d)
		require.NoError(t, err)
		require.JSONEq(t, fmt.Sprintf(input, false), string(fixed))
	}
}

func TestAutoFixJSONRejectsUnsupportedFix(t *testing.T) {
	d, err := NewDashboard([]byte(`{"title":"x","editable":true}`))
	require.NoError(t, err)
	rules := RuleSet{}
	rules.Add(NewDashboardRuleFunc("custom", "", func(d Dashboard) DashboardRuleResults {
		r := DashboardRuleResults{}
		r.AddFixableError(d, "", func(d *Dashboard) { d.Title, d.Editable = "y", false })
		return r
	}))
	results, err := rules.Lint([]Dashboard{d})
	require.NoError(t, err)
	fixed, err := results.AutoFixJSON(d)
	require.ErrorContains(t, err, "could not apply all fixes")
	require.Nil(t, fixed)
	require.Equal(t, Error, results.MaximumSeverity())
}

func TestDashboardKeysAreCaseSensitive(t *testing.T) {
	const dashboard = `{"title":"x","Title":"y","editable":false,"Editable":true,
		"templating":{"list":[{"type":"custom","Type":"query","query":"up","refresh":1}]}}`
	for _, input := range []string{
		dashboard,
		`{"spec":` + dashboard + `}`,
		`{"apiVersion":"dashboard.grafana.app/v2","spec":{"title":"x","Title":"y","Editable":true}}`,
	} {
		results, dashboards := lintJSON(t, input)
		require.Equal(t, "x", dashboards[0].Title)
		fixed, err := results.AutoFixJSON(dashboards[0])
		require.NoError(t, err)
		require.Nil(t, fixed)
	}
}

func TestConfiguration(t *testing.T) {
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
