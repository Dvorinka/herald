# Herald Helm chart

Production chart for Herald: the HTTP API runs as `serve --no-worker`,
background loops (outbox delivery, webhook dispatch, alert evaluation)
run as the separate `worker` deployment, and goose migrations run as a
pre-install/pre-upgrade hook Job.

## Install

```bash
# Provide a Secret with HERALD_DATABASE_URL and HERALD_SECRET_KEY
# (base64 32-byte instance key), or pass them as values:
helm install herald deploy/helm/herald \
  --set databaseURL='postgres://herald:***@db:5432/herald?sslmode=require' \
  --set secretKey='<base64-32-byte-key>' \
  --set config.HERALD_PUBLIC_URL=https://herald.example.com
```

With an externally managed Secret:

```bash
helm install herald deploy/helm/herald \
  --set existingSecret=my-herald-env
```

The Secret must contain the keys `HERALD_DATABASE_URL` and
`HERALD_SECRET_KEY`. If `existingSecret` is empty, the chart renders
`databaseURL`/`secretKey` values into a chart-managed Secret — prefer
an external secret manager for real deployments.

## Key values

| Value | Default | Meaning |
|---|---|---|
| `image.repository` / `image.tag` | `herald` / chart `appVersion` | Container image |
| `apiReplicaCount` | `1` | API replicas (`serve --no-worker`) |
| `workerReplicaCount` | `1` | Worker replicas (`worker`) |
| `existingSecret` | `""` | Pre-provisioned env Secret |
| `databaseURL`, `secretKey` | `""` | Inline secret values (rendered Secret) |
| `config` | `{}` | Plain `HERALD_*` env vars |
| `service.port` | `8080` | Service port |
| `ingress.*` | disabled | Ingress for the dashboard/API |
| `serviceMonitor.enabled` | `false` | Prometheus Operator scrape of `/metrics` |
| `podDisruptionBudget.*` | enabled, minAvailable 1 | API PDB |
| `migrate.enabled` | `true` | Migration hook Job |

Probes: `/healthz` (liveness) and `/readyz` (readiness) on the API
deployment. The worker deployment exposes no probes (its loops are
internal); it has no Service.

Monitoring bundles that pair with this chart live in
`deploy/monitoring/` (Prometheus rules and a Grafana dashboard using
the exact `herald_http_*` series the API emits).
