package lint

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	dashv2 "github.com/grafana/grafana/apps/dashboard/pkg/apis/dashboard/v2"
)

// isV2APIVersion reports whether a kubernetes-shaped dashboard uses the v2
// schema (e.g. "dashboard.grafana.app/v2", "v2alpha1", "v2beta1"). The v2 spec
// is structurally different from the classic dashboard and is handled by a
// dedicated adapter.
func isV2APIVersion(apiVersion string) bool {
	v := apiVersion
	if i := strings.LastIndex(v, "/"); i >= 0 {
		v = v[i+1:]
	}
	return strings.HasPrefix(v, "v2")
}

// newDashboardFromV2 converts a v2 dashboard spec into the linter's internal
// Dashboard model so that all existing rules can run against it unchanged.
// If the spec cannot be fully parsed (e.g. a required field has the wrong type)
// we return a minimal Dashboard with APIVersion and Spec populated so that
// v2-required-fields-rule can report the specific problem rather than aborting.
func newDashboardFromV2(spec json.RawMessage, apiVersion string) (Dashboard, error) {
	var s dashv2.DashboardSpec
	if err := unmarshalExact(spec, &s); err != nil {
		// Partial parse to salvage the title for readable error messages.
		var partial struct {
			Title string `json:"title"`
		}
		_ = unmarshalExact(spec, &partial)
		return Dashboard{Title: partial.Title, APIVersion: apiVersion, Spec: spec, V2ParseError: true, V2ParseErrorMsg: err.Error()}, nil
	}

	panels, err := panelsFromV2(s.Elements)
	if err != nil {
		return Dashboard{}, err
	}

	d := Dashboard{
		Title:      s.Title,
		APIVersion: apiVersion,
		Panels:     panels,
		Spec:       spec,
	}
	if s.Editable != nil {
		d.Editable = *s.Editable
	}
	d.Templating.List = templatesFromV2(s.Variables)
	d.Annotations.List = annotationsFromV2(s.Annotations)
	return d, nil
}

// panelsFromV2 converts the v2 element map into the linter's panel slice.
// Library panels are skipped because they carry no inline spec to lint.
// Panels are sorted by id, then element name, so output is deterministic (the element map has no
// inherent order; layout/order is irrelevant to linting).
func panelsFromV2(elements map[string]dashv2.DashboardElement) ([]Panel, error) {
	var panels []Panel
	for _, name := range slices.Sorted(maps.Keys(elements)) {
		el := elements[name]
		if el.PanelKind == nil {
			continue
		}
		p, err := panelFromV2(el.PanelKind.Spec)
		if err != nil {
			return nil, err
		}
		panels = append(panels, p)
	}
	slices.SortStableFunc(panels, func(a, b Panel) int { return cmp.Compare(a.Id, b.Id) })
	return panels, nil
}

func panelFromV2(ps dashv2.DashboardPanelSpec) (Panel, error) {
	p := Panel{
		Id:          int(ps.Id),
		Title:       ps.Title,
		Description: deref(ps.Description),
		// In v2 the panel type is the visualization plugin id ("timeseries",
		// "stat", "table", "text", ...).
		Type:    ps.VizConfig.Group,
		Targets: targetsFromV2(ps.Data.Spec.Queries),
	}

	// The v2 fieldConfig and panel options mirror the classic JSON shape, so a
	// JSON round-trip is the most robust way to populate them. Surface any
	// failure so a malformed payload fails fast rather than being partially
	// linted.
	fc, err := json.Marshal(ps.VizConfig.Spec.FieldConfig)
	if err != nil {
		return Panel{}, fmt.Errorf("panel %q fieldConfig: %w", ps.Title, err)
	}
	var lf FieldConfig
	if err := json.Unmarshal(fc, &lf); err != nil {
		return Panel{}, fmt.Errorf("panel %q fieldConfig: %w", ps.Title, err)
	}
	p.FieldConfig = &lf

	opts, err := json.Marshal(ps.VizConfig.Spec.Options)
	if err != nil {
		return Panel{}, fmt.Errorf("panel %q options: %w", ps.Title, err)
	}
	p.Options = opts

	// Classic panels carry a panel-level datasource that the panel-datasource
	// rule inspects. v2 only has per-query datasources, so derive the panel
	// datasource from the first query.
	// TODO: add support for multiple datasources per panel in the rules and remove this hack.
	if len(p.Targets) > 0 {
		p.Datasource = p.Targets[0].Datasource
	}
	return p, nil
}

func targetsFromV2(queries []dashv2.DashboardPanelQueryKind) []Target {
	var targets []Target
	for _, q := range queries {
		instant, _ := q.Spec.Query.Spec["instant"].(bool)
		isRange, _ := q.Spec.Query.Spec["range"].(bool)
		targets = append(targets, Target{
			Instant: instant, Range: isRange,
			RefId:      q.Spec.RefId,
			Hide:       q.Spec.Hidden,
			Expr:       stringFromQuerySpec(q.Spec.Query, "expr"),
			Datasource: datasourceFromV2(q.Spec.Query),
		})
	}
	return targets
}

// datasourceFromV2 maps a v2 DataQuery datasource into the shape the linter's
// GetDataSource understands: a map with "uid" (the templated reference, e.g.
// "$datasource") and "type" (the query group, e.g. "prometheus"/"loki").
// The plugin group still identifies the datasource type when the UID is omitted.
func datasourceFromV2(q dashv2.DashboardDataQueryKind) interface{} {
	var uid string
	if q.Datasource != nil && q.Datasource.Name != nil {
		uid = *q.Datasource.Name
	}
	if uid == "" && q.Group == "" {
		return nil
	}
	m := map[string]interface{}{"uid": uid}
	if q.Group != "" {
		m["type"] = q.Group
	}
	return m
}

func templatesFromV2(vars []dashv2.DashboardVariableKind) []Template {
	var templates []Template
	for i, v := range vars {
		if t, ok := templateFromV2(v); ok {
			t.v2Index = i
			templates = append(templates, t)
		}
	}
	return templates
}

func templateFromV2(v dashv2.DashboardVariableKind) (Template, bool) {
	switch {
	case v.QueryVariableKind != nil:
		s := v.QueryVariableKind.Spec
		return Template{
			Type:       "query",
			Name:       s.Name,
			Label:      deref(s.Label),
			Multi:      s.Multi,
			IncludeAll: s.IncludeAll,
			AllValue:   deref(s.AllValue),
			Refresh:    refreshFromV2(s.Refresh),
			Query:      stringFromQuerySpec(s.Query, "query"),
			Datasource: datasourceFromV2(s.Query),
		}, true
	case v.DatasourceVariableKind != nil:
		s := v.DatasourceVariableKind.Spec
		return Template{
			Type:       "datasource",
			Name:       s.Name,
			Label:      deref(s.Label),
			Multi:      s.Multi,
			IncludeAll: s.IncludeAll,
			AllValue:   deref(s.AllValue),
			Refresh:    refreshFromV2(s.Refresh),
			// The datasource type drives prometheus/loki detection in the rules.
			Query: s.PluginId,
		}, true
	case v.CustomVariableKind != nil:
		s := v.CustomVariableKind.Spec
		return Template{Type: "custom", Name: s.Name, Label: deref(s.Label), Multi: s.Multi, IncludeAll: s.IncludeAll, AllValue: deref(s.AllValue), Query: s.Query}, true
	case v.IntervalVariableKind != nil:
		s := v.IntervalVariableKind.Spec
		return Template{Type: "interval", Name: s.Name, Label: deref(s.Label), Query: s.Query}, true
	case v.ConstantVariableKind != nil:
		s := v.ConstantVariableKind.Spec
		return Template{Type: "constant", Name: s.Name, Label: deref(s.Label), Query: s.Query}, true
	case v.TextVariableKind != nil:
		s := v.TextVariableKind.Spec
		return Template{Type: "textbox", Name: s.Name, Label: deref(s.Label), Query: s.Query}, true
	case v.AdhocVariableKind != nil:
		s := v.AdhocVariableKind.Spec
		return Template{Type: "adhoc", Name: s.Name, Label: deref(s.Label)}, true
	case v.GroupByVariableKind != nil:
		s := v.GroupByVariableKind.Spec
		return Template{Type: "groupby", Name: s.Name, Label: deref(s.Label), Multi: s.Multi}, true
	case v.SwitchVariableKind != nil:
		s := v.SwitchVariableKind.Spec
		return Template{Type: "switch", Name: s.Name, Label: deref(s.Label)}, true
	}
	return Template{}, false
}

func annotationsFromV2(anns []dashv2.DashboardAnnotationQueryKind) []Annotation {
	var out []Annotation
	for _, a := range anns {
		out = append(out, Annotation{
			Name:       a.Spec.Name,
			Datasource: datasourceFromV2(a.Spec.Query),
		})
	}
	return out
}

// stringFromQuerySpec extracts a string field from a v2 DataQuery's free-form
// spec map (the datasource-specific payload, e.g. {"expr": "..."} for a panel
// query or {"query": "label_values(...)"} for a query variable).
func stringFromQuerySpec(q dashv2.DashboardDataQueryKind, key string) string {
	if q.Spec == nil {
		return ""
	}
	if s, ok := q.Spec[key].(string); ok {
		return s
	}
	return ""
}

// refreshFromV2 maps the v2 string refresh enum to the classic integer the rules
// expect (2 == "On Time Range Change", which template-on-time-change-reload-rule
// requires for query variables).
func refreshFromV2(r dashv2.DashboardVariableRefresh) int {
	switch r {
	case dashv2.DashboardVariableRefreshOnTimeRangeChanged:
		return 2
	case dashv2.DashboardVariableRefreshOnDashboardLoad:
		return 1
	default: // "never" / unset
		return 0
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
