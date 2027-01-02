# Multi-select variables in PromQL

The linter checks each Prometheus target independently. It recognizes standard
Grafana references such as `$region`, `${region}` and `[[region]]`. Explicit
formats such as `${region:raw}` have their own interpolation semantics and are
skipped. Other standard references in the same matcher are still checked.

## Matcher operators

`target-multiselect-rule` reports an error when a variable with `multi` or
`includeAll` enabled is used in a label matcher with `=` or `!=`. The selection
can expand to a regular expression such as `(east|west)`. Use `=~` or `!~`
respectively, for example `up{location=~"$region"}`. Exact matches remain valid
for single-value variables without All.

The [job and instance rules](../index.md#job-and-instance-template-variables)
remain independently configurable. The generic checks defer to those rules
when they already report the same problem. A negative matcher needs
`!~` to preserve negation. The dedicated rules separately require positive
job and instance filters.

## Optional warnings

Both warnings are disabled by default. Enable either or both in `.lint`.

```yaml
multiSelect:
  warnOnBlankAllValue: true
  singleValueStats:
    - dashboard: Production
      panel: Health
```

## All expansion

`target-all-value-rule` warns once per referenced variable per target when
Include All is enabled and `allValue` is blank. Enumerating all options can
make queries large. Keep enumeration when the options intentionally restrict
the selected series. For example, replacing a list of production hosts with
`.+` could include development hosts. This check never changes the dashboard.

## Single-value Stat panels

`target-single-stat-rule` checks visible Prometheus queries on Stat panels
explicitly listed under `singleValueStats`. Supply an exact panel title.
Omitting the dashboard title selects that panel title across dashboards.
To check only one query, add a zero-based target index such as `targetIdx: 0`
to the panel entry.

For example, `avg by (region) (up{region=~"$region"})` can return a series per
region. A Stat reducer can still show a value per series. If the intended
result is one average across all matching series, use
`avg(up{region=~"$region"})`.

For range queries, `topk(1, ...)` can select different series at different
steps. Only an instant-only query guarantees a single winner.

The check estimates series counts from the PromQL expression. It cannot
predict actual label values, panel transformations or the combined output of
multiple targets.
