package lint

import "fmt"

func NewAnnotationDatasourceRule() *DashboardRuleFunc {
	return &DashboardRuleFunc{
		name:        "annotation-datasource-rule",
		description: "Checks that each annotation uses a templated datasource.",
		fn: func(d Dashboard) DashboardRuleResults {
			results := DashboardRuleResults{}
			templates := make(map[string]struct{})
			for _, variable := range d.GetTemplateByType("datasource") {
				templates["$"+variable.Name] = struct{}{}
				templates["${"+variable.Name+"}"] = struct{}{}
			}
			for _, annotation := range d.Annotations.List {
				source, err := annotation.GetDataSource()
				if err != nil {
					results.AddError(d, fmt.Sprintf("annotation '%s' has invalid datasource: %v", annotation.Name, err))
					continue
				}
				if isBuiltinDatasource(source) {
					continue
				}
				if _, ok := templates[source.UID]; !ok {
					results.AddError(d, fmt.Sprintf("annotation '%s' does not use a templated datasource, uses '%s'", annotation.Name, source.UID))
				}
			}
			return results
		},
	}
}
