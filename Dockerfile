FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG TARGETPLATFORM
WORKDIR /dashboards
COPY $TARGETPLATFORM/dashboard-linter /usr/local/bin/dashboard-linter
COPY LICENSE /usr/share/licenses/dashboard-linter/LICENSE
USER 65534:65534
ENTRYPOINT ["/usr/local/bin/dashboard-linter"]
