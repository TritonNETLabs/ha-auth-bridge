# ha-auth-bridge

> ⚠️ **WARNING:** This project is still in development and not yet ready for production use.

Uses a Home Assistant login to authenticate users to another web app behind Traefik, such as Grafana.

![Architecture](./docs/architecture.png)

| Component | Location | Runs in |
| --- | --- | --- |
| Authentication Card | `custom_components/auth_verify/frontend/ha_auth_card.js` | Browser, on a Home Assistant dashboard |
| Authentication Middleware | `main.go`, `go.mod`, `.traefik.yml` | Traefik |
| Authentication Verify | `custom_components/auth_verify/` | Home Assistant |

Traefik needs the plugin files at the repo root, and Home Assistant needs the integration under `custom_components/`.

## How it works

1. The card copies the user's Home Assistant access token into the `haatc` cookie and shows the target app in an iframe.
2. The middleware reads that cookie on each request and sends the token to the verify endpoint in Home Assistant.
3. Home Assistant checks the token. The integration checks that the caller is in the trusted subnet, then returns the email address configured for the requested module.
4. The middleware passes that email address to the target app in a request header.

The email address is set per module, so every Home Assistant user reaches the target app as the same account.

## Authentication Verify (Home Assistant integration)

Copy `custom_components/auth_verify` into Home Assistant's `custom_components` folder, then add this to `configuration.yaml` and restart:

```yaml
auth_verify:
  trusted_subnet: 10.0.0.0/8
  modules:
    - module: grafana
      email: viewer@example.com
```

The endpoint is `/api/auth_verify/<module>`.

## Authentication Card

The integration serves the card at `/auth_verify/ha_auth_card.js`. Add that URL as a dashboard resource of type JavaScript module, then use:

```yaml
type: custom:ha-auth-card
url: https://grafana.example.com/d-solo/...
css: "height: 400px"
```

The `ha_auth_card.js` at the repo root only re-exports the card, so that existing jsDelivr imports keep working. It does not work when copied on its own.

## Authentication Middleware (Traefik plugin)

To run it as a local plugin, put `main.go`, `go.mod` and `.traefik.yml` in `plugins-local/src/github.com/TritonNETLabs/ha-auth-bridge/` and add this to Traefik's static configuration:

```yaml
experimental:
  localPlugins:
    ha-auth-middleware:
      moduleName: github.com/TritonNETLabs/ha-auth-bridge
```

Then define the middleware:

```yaml
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata:
  name: ha-auth
spec:
  plugin:
    ha-auth-middleware:
      verificationEndpoint: "http://home-assistant/api/auth_verify/grafana"
      sourceHost: "https://grafana.ha.example.com"
      destinationHost: "https://grafana.example.com"
      destinationHeader: "X-authentik-email" # default
```

## History

This repo combines `ha-auth-card`, `ha-auth-middleware` and `ha-auth-verify`. The unprefixed `v*` tags up to `v2.0.1` are card releases. The other two repos' tags are kept as `ha-auth-middleware/v*` and `ha-auth-verify/v*`.
