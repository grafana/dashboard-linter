package lint

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAnnotationDatasourceRule(t *testing.T) {
	for _, tc := range []struct {
		name       string
		datasource interface{}
		wantError  bool
	}{
		{"hardcoded", map[string]interface{}{"type": "prometheus", "uid": "fixed"}, true},
		{"templated", map[string]interface{}{"type": "prometheus", "uid": "${datasource}"}, false},
		{"short template", "$datasource", false},
		{"built in", map[string]interface{}{"type": "grafana", "uid": "-- Grafana --"}, false},
		{"invalid", map[string]interface{}{"uid": 42}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Dashboard{Title: "test"}
			d.Templating.List = []Template{{Type: "datasource", Name: "datasource"}}
			d.Annotations.List = []Annotation{{Name: "deployment", Datasource: tc.datasource}}
			rules := NewRuleSet()
			rs, err := rules.Lint([]Dashboard{d})
			require.NoError(t, err)
			results := rs.ByRule()["annotation-datasource-rule"]
			require.Len(t, results, 1)
			if tc.wantError {
				require.Equal(t, Error, results[0].Result.Results[0].Severity)
			} else {
				require.Equal(t, Success, results[0].Result.Results[0].Severity)
			}
		})
	}
}
