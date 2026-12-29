# PocketGW
An llm-gateway that fits in a pocket.

# Le config (config.yaml)

```yaml
port: 8000
providers:
  - slug: provider1
    url: http(s)://provider1/v1
    secret: "proivder1 secret"
    fallback: http://fallback.provider1/v1
secrets:
  - "very secret"
```