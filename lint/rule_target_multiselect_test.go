package lint

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultiSelectMatchers(t *testing.T) {
	var d Dashboard
	if err := json.Unmarshal([]byte(`{"templating":{"list":[
 {"name":"datasource","type":"datasource","query":"prometheus"},
 {"name":"logs","type":"datasource","query":"loki"},
 {"name":"region","type":"custom","multi":true},
 {"name":"env","type":"custom","includeAll":true},
 {"name":"zone","type":"custom"}
 ]}}`), &d); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ expr, source, want string }{
		{"up{location='$region'}", "$datasource", "=~"},
		{"up{location!=`$region`}", "$datasource", "!~"},
		{`up{server="${region:raw}-$env"}`, "$datasource", "=~"},
		{`up{server="${region:raw}-${env:csv}"}`, "$datasource", ""},
		{`up{region="$region"}`, "$logs", ""},
		{`up{location="$region"}`, "$datasource", "=~"},
		{`up{env!="${env}"}`, "$datasource", "!~"},
		{`up{region="[[region]]"}`, "$datasource", "=~"},
		{`up{region=~"$region",env!~"$env"}`, "$datasource", ""},
		{`up{zone="$zone",env="$missing",region="${region:raw}"}`, "$datasource", ""},
		{`up{region="$region"`, "$datasource", ""},
	} {
		t.Run(tc.expr+tc.source, func(t *testing.T) {
			target := Target{Expr: tc.expr, Datasource: tc.source}
			rules := NewRuleSet()
			d.Panels = []Panel{{Type: "timeseries", Targets: []Target{target}}}
			results, err := rules.Lint([]Dashboard{d})
			if err != nil {
				t.Fatal(err)
			}
			var findings []Result
			for _, ctx := range results.ByRule()["target-multiselect-rule"] {
				for _, r := range ctx.Result.Results {
					if r.Severity != Success {
						findings = append(findings, r.Result)
					}
				}
			}
			if tc.want == "" {
				if len(findings) != 0 {
					t.Errorf("unexpected findings: %v", findings)
				}
			} else if len(findings) != 1 || findings[0].Severity != Error || !strings.Contains(findings[0].Message, tc.want) {
				t.Errorf("want one error suggesting %s, got %v", tc.want, findings)
			}
		})
	}
}

func TestMultiSelectWarnings(t *testing.T) {
	d := Dashboard{Title: "Production"}
	d.Templating.List = []Template{{Name: "env", IncludeAll: true}, {Name: "region", Multi: true}, {Name: "cluster", IncludeAll: true, AllValue: "prod-.+"}}
	p := Panel{Type: panelTypeStat, Title: "Health", Options: json.RawMessage(`{"reduceOptions":{"calcs":["lastNotNull"]}}`)}
	target := Target{Datasource: map[string]any{"uid": "prom", "type": Prometheus}}
	cfg := NewConfigurationFile()
	cfg.MultiSelect.WarnOnBlankAllValue = true
	cfg.MultiSelect.SingleValueStats = []ConfigurationEntry{{Dashboard: "Production", Panel: "Health"}}
	for _, tc := range []struct {
		expr      string
		all, stat bool
	}{
		{"rate(up{env=~'$env'}[$__rate_interval])", true, true},
		{"up{env=~`$env`}", true, true},
		{"sqrt(sum(up{env=~'$env'}))", true, false},
		{"max_over_time((sum(up{env=~'$env'}))[5m:])", true, false},
		{"quantile_over_time(0.9, (avg(up{env=~'$env'}))[5m:])", true, false},
		{"max_over_time((sum by (env) (up{env=~'$env'}))[5m:])", true, true},
		{"exp(ln(sum(up{env=~'$env'})))", true, false},
		{"sum(up{env=~'$env'}) or vector(0)", true, false},
		{"sum by (env) (sum(up{env=~'$env'}))", true, false},
		{"avg without (job) (sum(up{env=~'$env'})) or vector(0)", true, false},
		{"topk(2, sum(up{env=~'$env'}))", true, false},
		{"count_values('n', sum(up{env=~'$env'}))", true, true},
		{"absent(up{env=~'$env'}) or vector(0)", true, false},
		{"absent_over_time(up{env=~'$env'}[5m]) or vector(0)", true, false},
		{"absent(sum(up{env=~'$env',job='api'})) or vector(0)", true, false},
		{"absent(up{env=~'$env',job='api'}) or vector(0)", true, true},
		{"absent_over_time(up{env=~'$env',job='api'}[5m]) or vector(0)", true, true},
		{"label_replace(sum(up{env=~'$env'}), 'display', 'Total', '', '')", true, false},
		{"label_join(sum(up{env=~'$env'}), 'display', '-', 'env', 'job')", true, false},
		{"label_replace(sum(up{env=~'$env'}), 'display', 'Total', '', '') or vector(0)", true, true},
		{"label_join(sum(up{env=~'$env'}), 'display', '-', 'env', 'job') or vector(0)", true, true},
		{"label_join(up{env=~'$env'}, 'display', '-', 'env', 'job')", true, true},
		{"hour(max(up{env=~'$env'}))", true, false},
		{"histogram_fraction(0, 1, sum by (le) (rate(http_duration_bucket{env=~'$env'}[5m])))", true, false},
		{"sum(up{env=~'$env'}) and on() up", true, false},
		{"sum(up{env=~'$env'}) unless on() up", true, false},
		{"up{env=~'$env'} and on() sum(up)", true, true},
		{"up{env=~'$env'} unless on() sum(up)", true, true},
		{"(sum(up{env=~'$env'}) and on() up) or vector(0)", true, false},
		{"topk(1, up{env=~'$env'}) or vector(0)", true, true},
		{"histogram_quantile(0.95, sum by (le) (rate(http_duration_bucket{env=~'$env'}[5m])))", true, false},
		{"histogram_quantile(0.95, avg by (le) (rate(http_duration_bucket{env=~'$env'}[5m])))", true, false},
		{"histogram_fraction(0, 1, max by (le) (rate(http_duration_bucket{env=~'$env'}[5m])))", true, false},
		{"histogram_quantile(0.95, topk by (le) (1, http_duration_bucket{env=~'$env'}))", true, true},
		{"histogram_quantile(0.95, count_values by (le) ('n', http_duration_bucket{env=~'$env'}))", true, true},
		{"histogram_quantile(0.95, (sum by (le) (rate(http_duration_bucket{env=~'$env'}[5m]))))", true, false},
		{"histogram_quantile(0.95, sum by (le,env) (rate(http_duration_bucket{env=~'$env'}[5m])))", true, true},

		{`up{env=~"$env"} + down{env=~"$env"}`, true, true},
		{`sum(up{env=~"$env"})`, true, false},
		{`round(avg(up{env=~"$env"}))`, true, false},
		{`topk(1,up{env=~"$env"})`, true, true},
		{`topk(2,up{env=~"$env"})`, true, true},
		{`topk by (region) (1,up{env=~"$env"})`, true, true},
		{`sum by(region) (up{region=~"$region"})`, false, true},
		{`avg(up{cluster=~"$cluster"})`, false, false},
		{`up{cluster=~"$cluster"}`, false, true},
		{`up{region="west"}`, false, false},
		{`sum(up{region=~"$region"}) / 2`, false, false},
		{`sum without (instance) (up{region=~"$region"})`, false, true},
		{`up{env=~"$env"`, false, false},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			target.Expr = tc.expr
			for _, check := range []struct {
				rule *TargetRuleFunc
				want bool
			}{
				{newTargetAllValueRule(cfg), tc.all},
				{newTargetSingleStatRule(cfg.MultiSelect.SingleValueStats), tc.stat},
				{newTargetAllValueRule(NewConfigurationFile()), false},
				{newTargetSingleStatRule(nil), false},
			} {
				got := check.rule.fn(d, p, target).Results
				if check.want {
					if len(got) != 1 || got[0].Severity != Warning || got[0].Fix != nil {
						t.Errorf("%s: expected one warning without a fix, got %v", check.rule.Name(), got)
					}
				} else if len(got) != 0 {
					t.Errorf("%s: unexpected findings %v", check.rule.Name(), got)
				}
			}
		})
	}
	target.Expr = `up{env=~"$env"}`
	for _, panel := range []Panel{{Title: "Other", Type: panelTypeStat}, {Title: "Health", Type: panelTypeTimeSeries}} {
		if got := newTargetSingleStatRule(cfg.MultiSelect.SingleValueStats).fn(d, panel, target); len(got.Results) != 0 {
			t.Errorf("unexpected warning for %s", panel.Title)
		}
	}
	target.Datasource = map[string]any{"uid": "logs", "type": Loki}
	d.Templating.List = append(d.Templating.List, Template{Name: "datasource", Type: "datasource", Query: Prometheus})
	for _, rule := range []*TargetRuleFunc{newTargetAllValueRule(cfg), newTargetSingleStatRule(cfg.MultiSelect.SingleValueStats), newTargetMultiSelectRule(cfg)} {
		target.Expr = `up{env="$env"}`
		if got := rule.fn(d, p, target); len(got.Results) != 0 {
			t.Errorf("%s: unexpected Loki finding", rule.Name())
		}
	}
}

func TestMultiSelectDedicatedRules(t *testing.T) {
	for _, name := range []string{"job", "instance"} {
		d := Dashboard{}
		d.Templating.List = []Template{{Name: "datasource", Type: "datasource", Query: Prometheus}, {Name: name, Multi: true, IncludeAll: true}}
		cfg := NewConfigurationFile()
		cfg.MultiSelect.WarnOnBlankAllValue = true
		target := Target{Expr: `up{` + name + `="$` + name + `"}`}
		for _, rule := range []*TargetRuleFunc{newTargetMultiSelectRule(cfg), newTargetAllValueRule(cfg)} {
			if len(rule.fn(d, Panel{}, target).Results) != 0 {
				t.Errorf("%s duplicated a dedicated %s finding", rule.Name(), name)
			}
			cfg.Exclusions["target-"+name+"-rule"] = nil
			cfg.Exclusions["template-"+name+"-rule"] = nil
			if len(rule.fn(d, Panel{}, target).Results) != 1 {
				t.Errorf("%s missed %s with dedicated rules excluded", rule.Name(), name)
			}
			clear(cfg.Exclusions)
		}
	}
}

func TestMultiSelectV2(t *testing.T) {
	d, err := NewDashboard([]byte(strings.Replace(v2Dashboard, `"multi": true`, `"includeAll": true`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	v := getTemplate(d, "cluster")
	if v == nil || !v.IncludeAll || v.Multi {
		t.Fatalf("unexpected v2 variable: %+v", v)
	}
	p := d.GetPanels()[0]
	if len(newTargetMultiSelectRule(NewConfigurationFile()).fn(d, p, p.Targets[0]).Results) != 1 {
		t.Fatal("expected an error for an Include All variable in a v2 query")
	}
}

func TestMultiSelectConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".lint")
	err := os.WriteFile(path, []byte(`multiSelect:
  warnOnBlankAllValue: true
  singleValueStats:
    - dashboard: Production
      panel: Health
exclusions:
  target-job-rule:
  template-job-rule:
`), 0600)
	if err != nil {
		t.Fatal(err)
	}
	cfg := NewConfigurationFile()
	if err := cfg.Load(path); err != nil {
		t.Fatal(err)
	}
	d := Dashboard{Title: "Production"}
	d.Templating.List = []Template{{Name: "datasource", Type: "datasource", Query: Prometheus}, {Name: "job", Type: "query", IncludeAll: true}}
	d.Panels = []Panel{{Title: "Health", Type: panelTypeStat, Targets: []Target{{Expr: `up{job="$job"}`}}}}
	rules := NewRuleSetWithConfig(cfg)
	results, err := rules.Lint([]Dashboard{d})
	if err != nil {
		t.Fatal(err)
	}
	results.Configure(cfg)
	byRule := results.ByRule()
	for rule, want := range map[string]Severity{
		"target-multiselect-rule": Error,
		"target-all-value-rule":   Warning,
		"target-single-stat-rule": Warning,
		"target-job-rule":         Exclude,
	} {
		ctx := byRule[rule]
		if len(ctx) != 1 || len(ctx[0].Result.Results) != 1 || ctx[0].Result.Results[0].Severity != want {
			t.Errorf("%s: want one result of severity %v, got %+v", rule, want, ctx)
		}
	}
}

func TestMultiSelectMatcherAliases(t *testing.T) {
	for _, name := range []string{"job", "instance"} {
		d := Dashboard{}
		d.Templating.List = []Template{{Name: "datasource", Type: "datasource", Query: Prometheus}, {Name: name, Multi: true}}
		cfg := NewConfigurationFile()
		for _, ref := range []string{"$" + name, "${" + name + "}", "[[" + name + "]]"} {
			target := Target{Expr: fmt.Sprintf("up{%s=\"%s\"}", name, ref)}
			dedicated := newTargetRequiredMatcherRule(name)
			generic := newTargetMultiSelectRule(cfg)
			failures := dedicated.fn(d, Panel{}, target).Results
			if len(failures) != 1 || !strings.Contains(failures[0].Message, "=~") || len(generic.fn(d, Panel{}, target).Results) != 0 {
				t.Errorf("%s: want one dedicated operator error", ref)
			}
			cfg.Exclusions[dedicated.Name()] = nil
			if len(generic.fn(d, Panel{}, target).Results) != 1 {
				t.Errorf("%s: missing generic error", ref)
			}
			delete(cfg.Exclusions, dedicated.Name())
			target.Expr = fmt.Sprintf("up{%s!=\"%s\"}", name, ref)
			failures = dedicated.fn(d, Panel{}, target).Results
			if len(failures) != 1 || !strings.Contains(failures[0].Message, "!~") || strings.Contains(failures[0].Message, "=~") || len(generic.fn(d, Panel{}, target).Results) != 0 {
				t.Errorf("%s: expected one negative matcher diagnostic", ref)
			}
			cfg.Exclusions[dedicated.Name()] = nil
			failures = generic.fn(d, Panel{}, target).Results
			if len(failures) != 1 || !strings.Contains(failures[0].Message, "!~") {
				t.Errorf("%s: expected negative matcher diagnostic when dedicated rule excluded", ref)
			}
			delete(cfg.Exclusions, dedicated.Name())
			target.Expr = fmt.Sprintf("up{%s=~\"%s\"}", name, ref)
			if len(dedicated.fn(d, Panel{}, target).Results) != 0 {
				t.Errorf("valid matcher rejected for %s", ref)
			}
		}
	}
}

func TestMultiSelectUnnamedV2(t *testing.T) {
	raw := strings.Replace(v2Dashboard, `"datasource": { "name": "$datasource" },`, "", 1)
	for _, group := range []string{Prometheus, Loki} {
		d, err := NewDashboard([]byte(strings.ReplaceAll(raw, `"group": "prometheus"`, `"group": "`+group+`"`)))
		if err != nil {
			t.Fatal(err)
		}
		p := d.GetPanels()[0]
		// A mixed panel may inherit its first query's unrelated datasource.
		other := Prometheus
		if group == Prometheus {
			other = Loki
		}
		d.Templating.List = append([]Template{{Type: "datasource", Name: "other", Query: other}}, d.Templating.List...)
		p.Datasource = "$other"
		got := newTargetMultiSelectRule(NewConfigurationFile()).fn(d, p, p.Targets[0])
		if (len(got.Results) > 0) != (group == Prometheus) {
			t.Errorf("group %s: unexpected results %+v", group, got)
		}
	}
}

func TestMultiSelectPanelScope(t *testing.T) {
	cfg := NewConfigurationFile()
	cfg.MultiSelect.WarnOnBlankAllValue = true
	p := Panel{Type: panelTypeStat, Title: "Health", Datasource: map[string]any{"uid": "prom", "type": Prometheus}}
	d := Dashboard{Title: "Production"}
	d.Templating.List = []Template{{Name: "job", IncludeAll: true}}
	target := Target{Expr: "up{job=~\"$job\"}"}
	if len(newTargetAllValueRule(cfg).fn(d, p, target).Results) != 1 {
		t.Error("missing All warning without a dashboard datasource")
	}
	stat := newTargetSingleStatRule([]ConfigurationEntry{{Panel: "Health"}})
	if len(stat.fn(d, p, target).Results) != 1 {
		t.Error("panel-only config should match any dashboard")
	}
	if len(newTargetSingleStatRule([]ConfigurationEntry{{}}).fn(d, p, target).Results) != 0 {
		t.Error("blank panel must not opt in")
	}
	target.Hide = true
	if len(stat.fn(d, p, target).Results) != 0 {
		t.Error("hidden target should be ignored")
	}
	target.Hide = false
	d.Templating.List = append(d.Templating.List, Template{Type: "datasource", Query: Prometheus})
	p.Datasource = map[string]any{"uid": "logs", "type": Loki}
	if len(stat.fn(d, p, target).Results) != 0 {
		t.Error("inherited Loki datasource should be ignored")
	}
}

func TestMultiSelectTargetIndex(t *testing.T) {
	for _, key := range []string{"targetIdx", "targetidx"} {
		cfg := NewConfigurationFile()
		path := filepath.Join(t.TempDir(), ".lint")
		if err := os.WriteFile(path, []byte("multiSelect:\n  singleValueStats:\n    - panel: Health\n      "+key+": 0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := cfg.Load(path); err != nil {
			t.Fatal(err)
		}
		entry := cfg.MultiSelect.SingleValueStats[0]
		if entry.TargetIdx != "0" || entry.IsMatch(ResultContext{Target: &Target{Idx: 1}}) {
			t.Errorf("%s did not limit the target", key)
		}
	}
}

func TestNilRuleSetConfig(t *testing.T) {
	rules := NewRuleSetWithConfig(nil)
	if len(rules.Rules()) == 0 {
		t.Fatal("missing default rules")
	}
}

func TestMultiSelectStatFallback(t *testing.T) {
	d := Dashboard{}
	d.Templating.List = []Template{{Name: "env", Multi: true}}
	p := Panel{Type: panelTypeStat, Title: "Health", Datasource: map[string]any{"type": Prometheus}}
	rule := newTargetSingleStatRule([]ConfigurationEntry{{Panel: p.Title}})
	for _, tc := range []struct {
		expr          string
		instant, warn bool
	}{
		{"topk(1, up{env=~'$env'}) or on() vector(0)", true, false},
		{"topk(1, sum(up{env=~'$env'})) or vector(0)", true, false},
		{"topk(1, up{env=~'$env'}) or vector(0)", true, true},
		{"topk(1, up{env=~'$env'}) or on(env) vector(0)", true, true},
		{"up{env=~'$env'} or on() vector(0)", true, true},
		{"topk(1, down) or on() up{env=~'$env'}", true, true},
		{"absent(up{env='$env'}) or on() vector(0)", false, true},
		{"absent(up{env='$env'}) or on() vector(0)", true, false},
	} {
		target := Target{Expr: tc.expr, Instant: tc.instant, Range: !tc.instant}
		if got := rule.fn(d, p, target); (len(got.Results) > 0) != tc.warn {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestMultiSelectRankingMode(t *testing.T) {
	d := Dashboard{}
	d.Templating.List = []Template{{Name: "region", Multi: true}}
	p := Panel{Type: panelTypeStat, Title: "Health", Datasource: map[string]any{"uid": "prom", "type": Prometheus}}
	rule := newTargetSingleStatRule([]ConfigurationEntry{{Panel: "Health"}})
	for _, op := range []string{"topk", "bottomk"} {
		for _, tc := range []struct{ instant, isRange, warn bool }{{true, false, false}, {false, false, true}, {false, true, true}, {true, true, true}} {
			target := Target{Expr: op + "(1, up{region=~\"$region\"})", Instant: tc.instant, Range: tc.isRange}
			if got := rule.fn(d, p, target); (len(got.Results) > 0) != tc.warn {
				t.Errorf("%s %+v: got %v", op, tc, got)
			}
		}
	}
	raw := strings.Replace(v2Dashboard, `"expr":`, `"instant":true,"range":true,"expr":`, 1)
	v2, err := NewDashboard([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	target := v2.GetPanels()[0].Targets[0]
	if target.Instant != true || target.Range != true {
		t.Fatal("v2 target lost query modes")
	}
}

func TestMultiSelectWarningDowngrade(t *testing.T) {
	cfg := NewConfigurationFile()
	cfg.Warnings["target-multiselect-rule"] = nil
	for before, want := range map[Severity]Severity{Success: Quiet, Error: Warning, Exclude: Exclude} {
		ctx := newResultContext("target-multiselect-rule", "d", "p", "0", before)
		if got := cfg.Apply(ctx).Result.Results[0].Severity; got != want {
			t.Errorf("severity %v: got %v, want %v", before, got, want)
		}
	}
}

func TestMultiSelectTypeOnlyDatasource(t *testing.T) {
	cfg := NewConfigurationFile()
	cfg.MultiSelect.WarnOnBlankAllValue = true
	for _, plugin := range []string{Prometheus, Loki} {
		d := Dashboard{}
		d.Templating.List = []Template{{Name: "region", IncludeAll: true}}
		if plugin == Loki {
			d.Templating.List = append(d.Templating.List, Template{Type: "datasource", Query: Prometheus})
		}
		for _, inherit := range []bool{true, false} {
			p := Panel{Type: panelTypeStat, Title: "Health"}
			target := Target{Expr: "up{region=\"$region\"}", Datasource: map[string]any{"type": plugin}}
			if inherit {
				p.Datasource, target.Datasource = target.Datasource, nil
			}
			for _, rule := range []*TargetRuleFunc{newTargetMultiSelectRule(cfg), newTargetAllValueRule(cfg), newTargetSingleStatRule([]ConfigurationEntry{{Panel: p.Title}})} {
				got := rule.fn(d, p, target)
				if (len(got.Results) > 0) != (plugin == Prometheus) {
					t.Errorf("%s type %s inherited=%t: %v", rule.Name(), plugin, inherit, got)
				}
			}
		}
	}
}

func TestMultiSelectInstantSubquery(t *testing.T) {
	d := Dashboard{}
	d.Templating.List = []Template{{Name: "region", Multi: true}}
	p := Panel{Type: panelTypeStat, Title: "Health"}
	target := Target{Instant: true, Datasource: map[string]any{"uid": "prom", "type": Prometheus}, Expr: "max_over_time((topk(1,up{region=~\"$region\"}))[5m:])"}
	if got := newTargetSingleStatRule([]ConfigurationEntry{{Panel: p.Title}}).fn(d, p, target); len(got.Results) != 1 {
		t.Error("ranking in a subquery can change across steps even for an instant outer query")
	}
}

func TestMultiSelectClassicQueryModes(t *testing.T) {
	d, err := NewDashboard([]byte(`{"panels":[{"type":"stat","targets":[
		{"datasource":{"type":"grafana-googlesheets-datasource"},"range":"Sheet1!A1:B10","instant":"custom"},
		{"datasource":{"type":"prometheus"},"instant":true,"range":false}
	]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	targets := d.GetPanels()[0].Targets
	if targets[0].Range != "Sheet1!A1:B10" || targets[1].Instant != true || targets[1].Range != false {
		t.Fatalf("unexpected classic query modes: %+v", targets)
	}
}

func TestMultiSelectExportedDatasource(t *testing.T) {
	cfg := NewConfigurationFile()
	cfg.MultiSelect.WarnOnBlankAllValue = true
	p := Panel{Type: panelTypeStat, Title: "Health", Datasource: "${DS_PROMETHEUS}"}
	d := Dashboard{Inputs: []Input{
		{Name: "DS_PROMETHEUS", Type: "datasource", PluginID: Prometheus},
		{Name: "DS_LOKI", Type: "datasource", PluginID: Loki},
	}}
	d.Templating.List = []Template{{Name: "region", IncludeAll: true}}
	for _, tc := range []struct {
		ref  any
		want bool
	}{
		{nil, true},
		{map[string]any{"uid": "${DS_PROMETHEUS}"}, true},
		{"${DS_LOKI}", false},
		{map[string]any{"uid": "$DS_LOKI"}, false},
	} {
		dashboard := d
		if !tc.want {
			dashboard.Templating.List = []Template{{Name: "region", IncludeAll: true}, {Name: "default", Type: "datasource", Query: Prometheus}}
		}
		target := Target{Expr: "up{region='$region'}", Datasource: tc.ref}
		for _, rule := range []*TargetRuleFunc{newTargetMultiSelectRule(cfg), newTargetAllValueRule(cfg), newTargetSingleStatRule([]ConfigurationEntry{{Panel: p.Title}})} {
			if got := rule.fn(dashboard, p, target); (len(got.Results) > 0) != tc.want {
				t.Errorf("%s datasource %v: %v", rule.Name(), tc.ref, got)
			}
		}
	}
}

func TestMultiSelectMixtoolExclusions(t *testing.T) {
	for _, name := range []string{"job", "instance"} {
		t.Run(name, func(t *testing.T) {
			d := Dashboard{Title: "Production"}
			d.Templating.List = []Template{
				{Name: "datasource", Type: "datasource", Query: Prometheus},
				{Name: name, Multi: true},
			}
			target := Target{Expr: fmt.Sprintf("up{%s=\"$%s\"}", name, name)}
			d.Panels = []Panel{{Title: "Health", Targets: []Target{target, target}}}

			// Mixtool uses the default rules and applies .lint to each result afterwards.
			rules := NewRuleSet()
			results, err := rules.Lint([]Dashboard{d})
			if err != nil {
				t.Fatal(err)
			}
			cfg := NewConfigurationFile()
			dedicated := "target-" + name + "-rule"
			cfg.Exclusions[dedicated] = &ConfigurationRuleEntries{Entries: []ConfigurationEntry{{TargetIdx: "0"}}}
			byRule := results.ByRule()
			for rule, want := range map[string][]Severity{
				dedicated:                 {Exclude, Error},
				"target-multiselect-rule": {Error, Quiet},
			} {
				if len(byRule[rule]) != len(want) {
					t.Fatalf("%s: want one result per target", rule)
				}
				for _, ctx := range byRule[rule] {
					got := cfg.Apply(ctx).Result.Results
					if len(got) != 1 || got[0].Severity != want[ctx.Target.Idx] {
						t.Errorf("%s target %d: want severity %v, got %+v", rule, ctx.Target.Idx, want[ctx.Target.Idx], got)
					} else if rule == "target-multiselect-rule" && ctx.Target.Idx == 0 && !strings.Contains(got[0].Message, "=~") {
						t.Errorf("missing regex suggestion: %s", got[0].Message)
					}
				}
			}
		})
	}
}
