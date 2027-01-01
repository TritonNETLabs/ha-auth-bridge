# ha-auth-bridge

[![Latest release](https://img.shields.io/github/v/release/TritonNETLabs/ha-auth-bridge)](https://github.com/TritonNETLabs/ha-auth-bridge/releases/latest)
[![Release workflow](https://github.com/TritonNETLabs/ha-auth-bridge/actions/workflows/release.yml/badge.svg)](https://github.com/TritonNETLabs/ha-auth-bridge/actions/workflows/release.yml)
[![License](https://img.shields.io/github/license/TritonNETLabs/ha-auth-bridge)](LICENSE)
[![Open issues](https://img.shields.io/github/issues/TritonNETLabs/ha-auth-bridge)](https://github.com/TritonNETLabs/ha-auth-bridge/issues)
[![Last commit](https://img.shields.io/github/last-commit/TritonNETLabs/ha-auth-bridge)](https://github.com/TritonNETLabs/ha-auth-bridge/commits/master)
[![Home Assistant custom integration](https://img.shields.io/badge/Home%20Assistant-custom%20integration-41BDF5?logo=homeassistant&logoColor=white)](#1-home-assistant-integration)
[![Traefik local plugin](https://img.shields.io/badge/Traefik-local%20plugin-24A1C1?logo=traefikproxy&logoColor=white)](#2-traefik-plugin)

**Show another web app inside a Home Assistant dashboard, without a second login.**

> [!WARNING]
> This project is still in development and not yet ready for production use.

## What is it?

Many self-hosted apps have their own login, so embedding one in a Home Assistant dashboard shows a login page instead of the app. ha-auth-bridge lets the Home Assistant login open the app too.

It works with any web app that is behind [Traefik](https://traefik.io/traefik/) and can sign a user in from a request header, which is often called "auth proxy", "header" or "trusted header" authentication. [Grafana](#example-grafana) is one example.

- **No second login:** anyone signed in to Home Assistant can open the app from a dashboard.
- **Home Assistant tokens stay private:** the browser gets a random pass that works for one app, for 10 minutes. The app never sees the pass or a Home Assistant token.
- **Passes end with the login:** a pass stops working within 5 seconds of its user logging out or being disabled.
- **Nothing loaded from a CDN:** Home Assistant serves the dashboard card itself.

Please read [Security and limits](#security-and-limits) before you use it. In particular, every Home Assistant user shares one account in the app.

## How it works

```mermaid
flowchart LR
    subgraph browser["Browser, on a Home Assistant dashboard"]
        card["<b>Card</b><br/>ha-auth-card"]
        frame["App in an iframe"]
        card -- "shows" --> frame
    end

    subgraph ha["Home Assistant"]
        verify["<b>Integration</b><br/>auth_verify"]
    end

    subgraph traefik["Traefik"]
        plugin["<b>Plugin</b><br/>ha-auth-middleware"]
    end

    app["<b>Your app</b><br/>such as Grafana"]

    card -- "1. Asks for a pass" --> verify
    verify -- "2. Sets the pass cookie" --> card
    frame -- "3. Request with the pass" --> plugin
    plugin -- "4. Is this pass valid?" --> verify
    verify -- "5. Yes, and the email" --> plugin
    plugin -- "6. Request with the email,<br/>without the pass" --> app
```

The bridge has three parts, and all of them are needed:

| Part | Runs in | Files |
| --- | --- | --- |
| Card | Browser | `custom_components/auth_verify/frontend/` |
| Integration | Home Assistant | `custom_components/auth_verify/` |
| Plugin | Traefik | `main.go`, `go.mod`, `.traefik.yml` |

<details>
<summary>The same steps in detail</summary>

```mermaid
sequenceDiagram
    participant C as Card
    participant H as Integration
    participant T as Plugin
    participant A as App

    C->>H: POST /api/auth_verify/myapp/pass, with the user's login
    H-->>C: Cookie ha_auth_pass_myapp, valid for 10 minutes
    Note over C: Opens the app in an iframe

    C->>T: Request to myapp.ha.example.com, with the cookie
    opt Pass not checked in the last 5 seconds
        T->>H: GET /api/auth_verify/myapp, with the pass
        H-->>T: viewer@example.com
    end
    Note over T: Removes the pass and any identity headers
    T->>A: Request with X-User-Email: viewer@example.com
    A-->>C: Page, signed in as that user

    loop Every 5 minutes while the dashboard is open
        C->>H: Asks for a new pass
    end
```

- Each embedded app is a **module**. A pass is a random string that works for one module only.
- The cookie is `HttpOnly`, `Secure` and `SameSite=Strict`, so scripts on a page cannot read it.
- Passes are kept in memory. After Home Assistant restarts, open dashboards fetch a new pass and reload their panels.
- An invalid pass does not count as a failed Home Assistant login, so it cannot get Traefik banned.

</details>

## Requirements

- Home Assistant 2024.7 or later, opened at an HTTPS address.
- Traefik, in front of the app.
- An app that can sign users in from a request header, and can be shown in an iframe.
- An address for the app that is a **subdomain of Home Assistant's address**, also over HTTPS. Otherwise the browser does not send the cookie.

The examples below use these addresses. Replace them with your own:

| | Example |
| --- | --- |
| Home Assistant | `https://ha.example.com` |
| The app, as shown in the dashboard | `https://myapp.ha.example.com` |
| The app's own address | `https://myapp.example.com` |
| Module name | `myapp` |
| Account used in the app | `viewer@example.com` |

A certificate for `*.example.com` does not cover `myapp.ha.example.com`, so you may need another one.

## Installation

Use the integration and the plugin from the **same release**. Both are attached to [releases](https://github.com/TritonNETLabs/ha-auth-bridge/releases) from v3.0.0 on. Versions 2.x contain only the card and do not work with these steps.

### 1. Home Assistant integration

Install it in **one** of these ways:

- **Marketplace (Home Assistant 2026.11 or later):** go to **Settings > Marketplace**, select **Add from link** in the upper-right corner and enter `TritonNETLabs/ha-auth-bridge`. Then open it from the list and install it. Home Assistant asks you to connect GitHub if you have not done so.
- **HACS (Home Assistant 2026.10 or earlier):** open the three-dot menu, select **Custom repositories**, and add `https://github.com/TritonNETLabs/ha-auth-bridge` with the type **Integration**. Then download it.
- **By hand:** extract `auth_verify.zip` from the release into `custom_components/auth_verify` in Home Assistant's configuration folder.

Then add this to `configuration.yaml` and restart Home Assistant:

```yaml
auth_verify:
  trusted_subnet: 10.0.0.0/8
  modules:
    - module: myapp
      email: viewer@example.com
```

| Setting | Meaning |
| --- | --- |
| `trusted_subnet` | The subnet that Traefik connects from. Only addresses in it may check passes. Keep it as small as you can. |
| `module` | A name for the app. The plugin and the card use the same name. |
| `email` | The account that every Home Assistant user gets in the app. |

If `trusted_subnet` is missing or not valid, the integration does not load. The reason is shown in **Check configuration**, and in a notification after a restart.

### 2. Traefik plugin

Extract `traefik-plugin.zip` from the release into this folder, inside the working directory of Traefik:

```text
plugins-local/src/github.com/TritonNETLabs/ha-auth-bridge/
├── .traefik.yml
├── go.mod
└── main.go
```

In the official Traefik container image the working directory is `/`, so mount the folder at `/plugins-local`.

Add the plugin to Traefik's **static** configuration, then restart Traefik:

```yaml
experimental:
  localPlugins:
    ha-auth-middleware:
      moduleName: github.com/TritonNETLabs/ha-auth-bridge
```

> [!NOTE]
> Use `localPlugins` as shown, not `plugins`. Downloading the plugin from GitHub is not supported, because its Go module name does not have the `/v3` ending that Go expects for version 3.

### 3. Traefik middleware and route

Create one middleware for each app, and use it on the route for the address shown in the dashboard.

<details open>
<summary>Kubernetes</summary>

```yaml
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata:
  name: ha-auth-myapp
spec:
  plugin:
    ha-auth-middleware:
      verificationEndpoint: "http://home-assistant:8123/api/auth_verify/myapp"
      sourceHost: "https://myapp.ha.example.com"
      destinationHost: "https://myapp.example.com"
      destinationHeader: "X-User-Email"
---
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata:
  name: myapp-in-ha
spec:
  entryPoints: [websecure]
  routes:
    - kind: Rule
      match: Host(`myapp.ha.example.com`)
      middlewares:
        - name: ha-auth-myapp
      services:
        - name: myapp
          port: 80
  tls: {} # add your certificate here
```

</details>

<details>
<summary>File provider, for example with Docker</summary>

```yaml
http:
  middlewares:
    ha-auth-myapp:
      plugin:
        ha-auth-middleware:
          verificationEndpoint: "http://home-assistant:8123/api/auth_verify/myapp"
          sourceHost: "https://myapp.ha.example.com"
          destinationHost: "https://myapp.example.com"
          destinationHeader: "X-User-Email"
  routers:
    myapp-in-ha:
      entryPoints: [websecure]
      rule: Host(`myapp.ha.example.com`)
      middlewares: [ha-auth-myapp]
      service: myapp
      tls: {} # add your certificate here
  services:
    myapp:
      loadBalancer:
        servers:
          - url: "http://myapp:80"
```

</details>

| Setting | Required | Meaning |
| --- | --- | --- |
| `verificationEndpoint` | Yes | Home Assistant's address as Traefik reaches it, followed by `/api/auth_verify/` and the module name. |
| `sourceHost` | Yes | The app's address in the dashboard. |
| `destinationHost` | Yes | The address the app believes it is at. The plugin puts it in the `Host` header. Use the same value as `sourceHost` if the app has no other address. |
| `destinationHeader` | Yes | The header in which the app expects the user's email address. |
| `keepHeaders` | No | Headers to let through that are removed by default. See [Identity headers](#identity-headers). |
| `removeHeaders` | No | More headers to remove. |

If `verificationEndpoint` goes through another proxy, list that proxy in `trusted_proxies` in Home Assistant's `http` settings. Otherwise Home Assistant sees the proxy's address instead of Traefik's.

### 4. Your app

In the app's own settings:

1. Turn on sign-in from a request header, using the name you set as `destinationHeader`.
2. **Accept that header only from Traefik.** See [Security and limits](#security-and-limits).
3. Allow the app to be shown in an iframe.
4. Give the shared account only the access that every Home Assistant user may have, such as read-only.

#### Example: Grafana

```ini
[auth.proxy]
enabled = true
header_name = X-User-Email
header_property = email
# The addresses that Traefik connects from
whitelist = 10.0.0.10

[security]
allow_embedding = true
```

See Grafana's [auth proxy documentation](https://grafana.com/docs/grafana/latest/setup-grafana/configure-security/configure-authentication/auth-proxy/) for the other settings.

### 5. Dashboard card

In Home Assistant, go to **Settings > Dashboards**, open the top-right menu and select **Resources**. Add this URL as a **JavaScript module**:

```text
/auth_verify/ha_auth_card.js
```

Then add a manual card to a dashboard:

```yaml
type: custom:ha-auth-card
url: https://myapp.ha.example.com/
module: myapp
css: "height: 400px"
```

| Setting | Required | Meaning |
| --- | --- | --- |
| `url` | Yes | The page to show. |
| `module` | Yes | The module name from `configuration.yaml`. |
| `css` | No | Styles for the iframe, such as its height. |

## Security and limits

- **The app must accept the sign-in header only from Traefik.** Anyone who can reach the app another way can send the header themselves and become any user. Use a firewall, a network policy or the app's own list of trusted proxies.
- **Protect the app's other addresses too.** If Traefik also serves the app without this middleware, remove the sign-in header on that route, or a visitor can send it there.
- **Everyone shares one account per module.** The app cannot tell Home Assistant users apart.
- **Every Home Assistant user can open every module.** Access cannot be limited to some users. Hiding a dashboard from a user does not prevent it.
- **Open WebSockets are not checked again.** The pass is checked when the connection opens, so a live connection can continue after the user logs out.
- **The app opens only with a pass.** Its dashboard address answers `401` in a browser that has not recently shown the card.

### Identity headers

The plugin removes headers from the browser that could tell the app who the user is, such as `Authorization`, `Role` and `X-authentik-*`. The full list is `defaultRemoved` in [`main.go`](main.go). Because of this, API tokens do not work through this address by default.

- `keepHeaders: ["Authorization"]` lets a header through. Only do this if the app does not trust that header to say who the user is.
- `removeHeaders: ["X-Tenant-*"]` removes more headers.

A name can end with `*` to match every header that starts with it. The browser can never set `destinationHeader` itself.

## Troubleshooting

| What you see | What to check |
| --- | --- |
| The card says that Home Assistant is open at another address, or does not use HTTPS | Open Home Assistant at its HTTPS domain name, not at an IP address. The app must be on a subdomain of it. |
| The card says `Home Assistant answered 404` | The card's `module` is not in `configuration.yaml`, or Home Assistant was not restarted. |
| `Unauthorized: Missing pass` | The module name in `verificationEndpoint` differs from the card's, or the page was opened outside the dashboard. |
| `Unauthorized: Invalid or expired pass` | Reload the dashboard. |
| `Service Unavailable: Unable to check the Home Assistant login` | Traefik cannot reach Home Assistant within 5 seconds, its address is not in `trusted_subnet`, or the module has no `email`. The reason is in Traefik's log. |
| The app's own login page | The app does not accept `destinationHeader`, or does not trust Traefik's address. |
| An empty panel, or "refused to connect" | The app does not allow being shown in an iframe. |

## Upgrading from 2.x

Update the card, plugin and integration together. Older versions passed the Home Assistant token itself, and panels do not load while the versions differ. Two settings that used to have a default are now required:

- The card needs `module`. It used to be `grafana`.
- The plugin needs `destinationHeader`. It used to be `X-authentik-email`.

If you added the card from jsDelivr or as a HACS dashboard, change the dashboard resource to `/auth_verify/ha_auth_card.js`.

## Development

Traefik needs the plugin files at the repo root, and Home Assistant needs the integration under `custom_components/`, so both live in one repo. Run the plugin's tests with `go test ./...`.

The `ha_auth_card.js` at the repo root only re-exports the card, so that existing jsDelivr imports keep working. It does not work when copied on its own.

**Releases:** run the **Release ha-auth-bridge** workflow on GitHub. The major and minor version are `MAJOR` and `MINOR` at the top of [`release.yml`](.github/workflows/release.yml), and the patch version counts up by itself. The workflow writes the version into `manifest.json` inside the zip, so the `0.0.0` in the repo never needs changing.

**History:** this repo combines `ha-auth-card`, `ha-auth-middleware` and `ha-auth-verify`. The unprefixed `v*` tags up to `v2.0.1` are card releases. The other two repos' tags are kept as `ha-auth-middleware/v*` and `ha-auth-verify/v*`.

## License

[MIT](LICENSE). The bundled [Lit](https://lit.dev) 3.1.4 library has [its own license](custom_components/auth_verify/frontend/lit-core.LICENSE.txt).
