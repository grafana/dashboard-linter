package lint

import (
	"encoding/json"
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
		{`up{env=~"$env"} + down{env=~"$env"}`, true, true},
		{`sum(up{env=~"$env"})`, true, false},
		{`round(avg(up{env=~"$env"}))`, true, false},
		{`topk(1,up{env=~"$env"})`, true, false},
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
