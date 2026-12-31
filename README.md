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

1. The card asks the integration for a pass, using the user's normal Home Assistant login, and shows the target app in an iframe.
2. The integration creates a random pass for one module, valid for 10 minutes. Home Assistant sets it as the `ha_auth_pass_<module>` cookie, which is `HttpOnly`, `Secure` and `SameSite=Strict`. The card renews it every 5 minutes while the dashboard is open.
3. The middleware takes the pass out of each request and sends it to the integration. The target app never receives it. A valid pass is remembered for 5 seconds, so that a busy page does not ask Home Assistant for every request.
4. The integration checks that the caller is in the trusted subnet and that the pass is valid, then returns the email address configured for the module.
5. The middleware passes that email address to the target app in a request header.

A pass is not a Home Assistant token and cannot be used to sign in to Home Assistant. It stops working within 5 seconds of its user logging out or being disabled, or of Home Assistant restarting. Open dashboards then fetch a new one and reload their panels. An invalid pass does not count as a failed Home Assistant login.

The email address is set per module, so every Home Assistant user reaches the target app as the same account.

## Authentication Verify (Home Assistant integration)

Install it in one of these ways:

- **HACS:** add this repo as a custom repository of type Integration, then download it. This works for version 3.0.0 and later.
- **By hand:** extract `auth_verify.zip` from the [latest release](https://github.com/TritonNETLabs/ha-auth-bridge/releases/latest) into `custom_components/auth_verify` in Home Assistant's configuration folder.

Then add this to `configuration.yaml` and restart:

```yaml
auth_verify:
  trusted_subnet: 10.0.0.0/8
  modules:
    - module: myapp
      email: viewer@example.com
```

| Endpoint | Used by | Purpose |
| --- | --- | --- |
| `POST /api/auth_verify/<module>/pass` | Card | Sets the pass cookie. Needs a Home Assistant login. |
| `GET /api/auth_verify/<module>` | Middleware | Checks the pass in the `X-Auth-Verify-Pass` header. |

`trusted_subnet` is required, and is the subnet that Traefik connects from. If it is missing or not valid, Home Assistant does not load the integration, and shows the reason in **Check configuration** and in a notification after a restart.

The caller's address comes from Home Assistant, which only believes `X-Forwarded-For` when it is sent by one of the `trusted_proxies` in its `http` settings. If the middleware reaches Home Assistant through another proxy, that proxy must be listed there.

The cookie is set for the address Home Assistant is opened at, so the target app must be on a subdomain of it. For example, Home Assistant at `ha.example.com` and the target app at `myapp.ha.example.com`, both over HTTPS. At any other address, such as a plain IP address, the card shows a message that explains why the page cannot be opened.

## Authentication Card

The integration serves the card at `/auth_verify/ha_auth_card.js`. Add that URL as a dashboard resource of type JavaScript module, then use:

```yaml
type: custom:ha-auth-card
url: https://myapp.ha.example.com/
css: "height: 400px"
module: myapp
```

`module` is required, and is the name of the module in `configuration.yaml`.

The `ha_auth_card.js` at the repo root only re-exports the card, so that existing jsDelivr imports keep working. It does not work when copied on its own.

The card uses [Lit](https://lit.dev) 3.1.4, which the integration serves at `/auth_verify/lit-core.min.js`. Its licence is in `custom_components/auth_verify/frontend/lit-core.LICENSE.txt`.

## Upgrading from 2.x

The card, middleware and integration must be updated together, because older versions passed the Home Assistant token itself. Panels do not load while the versions differ. Two settings that used to have a default are now required:

- The card needs `module`. It used to be `grafana`.
- The middleware needs `destinationHeader`. It used to be `X-authentik-email`.

## Authentication Middleware (Traefik plugin)

To run it as a local plugin, extract `traefik-plugin.zip` from the same release as the integration into `plugins-local/src/github.com/TritonNETLabs/ha-auth-bridge/`. It contains `main.go`, `go.mod` and `.traefik.yml`. Then add this to Traefik's static configuration:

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
      verificationEndpoint: "http://home-assistant/api/auth_verify/myapp"
      sourceHost: "https://myapp.ha.example.com"
      destinationHost: "https://myapp.example.com"
      destinationHeader: "X-User-Email"
      # keepHeaders: ["Authorization"] # optional, see below
      # removeHeaders: ["X-Tenant-*"] # optional
```

`destinationHeader` is required. It is the header in which the target app expects the user's email address.

The last part of `verificationEndpoint` is the module name, which also selects the cookie to read.

If Home Assistant cannot be reached or does not answer within 5 seconds, the request is refused with status 503. Visitors see a plain message, and the reason is in Traefik's log.

Headers from the browser that could identify a user to the target app are removed, such as `Authorization`, `Role` and `X-authentik-*`. The full list is `defaultRemoved` in `main.go`. API tokens therefore do not work through this middleware, unless `keepHeaders` lets their header through. Only list a header there if the target app does not trust it to say who the user is. `removeHeaders` removes more headers. In both, a name can end with `*` to match every header that starts with it. The browser can never set `destinationHeader` itself.

## Releases

Run the **Release ha-auth-bridge** workflow on GitHub. Each release contains `auth_verify.zip`, which is the integration with the card, and `traefik-plugin.zip`.

The major and minor version are set by `MAJOR` and `MINOR` at the top of `.github/workflows/release.yml`. The patch version is one higher than the last release with the same major and minor version, or 0 if there is none. The workflow writes the version into the integration's `manifest.json` inside the zip, so the `0.0.0` in the repo never needs changing.

## History

This repo combines `ha-auth-card`, `ha-auth-middleware` and `ha-auth-verify`. The unprefixed `v*` tags up to `v2.0.1` are card releases. The other two repos' tags are kept as `ha-auth-middleware/v*` and `ha-auth-verify/v*`.
