// Lit 3.1.4, an unchanged copy of https://cdn.jsdelivr.net/gh/lit/dist@3.1.4/core/lit-core.min.js
import { LitElement, html, css } from "./lit-core.min.js";

const RETRY_MS = 10000;

/**
 * Keeps a pass for one module, which is one embedded app, in the browser while any card needs it.
 * The pass is an HttpOnly cookie set by Home Assistant, so this code never sees it.
 */
class PassKeeper {

    constructor(module) {
        this.module = module;
        this.cards = new Set();
        this.instance = undefined;  // Changes when Home Assistant restarts and forgets its passes
        this.renewAt = 0;
        this.expiresAt = 0;
        this.renewing = undefined;
        this.timer = undefined;

        // Timers stop while a device sleeps, so also check when the page is used again
        const onWake = () => {
            if (this.cards.size > 0 && !document.hidden && Date.now() >= this.renewAt) {
                this.renew();
            }
        };
        document.addEventListener("visibilitychange", onWake);
        window.addEventListener("online", onWake);

        // Home Assistant may have restarted, which clears its passes
        window.hassConnection?.then(({ conn }) => conn.addEventListener("ready", () => {
            if (this.cards.size > 0) {
                this.renew();
            }
        })).catch(() => {});
    }

    add(card) {
        this.cards.add(card);
        if (this.timer === undefined || Date.now() >= this.renewAt) {
            this.renew();
        } else {
            card.passReady(false);
        }
    }

    remove(card) {
        this.cards.delete(card);
        if (this.cards.size === 0) {
            this._clearTimer();
        }
    }

    _clearTimer() {
        clearTimeout(this.timer);
        this.timer = undefined;
    }

    renew() {
        if (!this.renewing) {
            this.renewing = this._renew().finally(() => { this.renewing = undefined; });
        }
        return this.renewing;
    }

    async _renew() {
        this._clearTimer();
        let delay = RETRY_MS;
        try {
            const { expires_in, instance } = await this._request();

            // Pages opened without a valid pass show an error, so they have to be loaded again
            const lapsed = this.instance !== undefined
                && (instance !== this.instance || Date.now() >= this.expiresAt);

            delay = expires_in * 1000 / 2;
            this.instance = instance;
            this.renewAt = Date.now() + delay;
            this.expiresAt = Date.now() + expires_in * 1000;
            this.cards.forEach((card) => card.passReady(lapsed));
        }
        catch (error) {
            console.error("Error getting a pass for " + this.module + ":", error);
            this.renewAt = 0;
            // The current pass may still work, so only report the error once it has expired
            const expired = Date.now() >= this.expiresAt;
            this.cards.forEach((card) => expired ? card.passFailed(error) : card.passReady(false));
        }
        if (this.cards.size > 0) {
            this.timer = setTimeout(() => this.renew(), delay);
        }
    }

    async _request() {
        const { auth } = await window.hassConnection;
        if (auth.expired) {
            await auth.refreshAccessToken();
        }

        const response = await fetch(`/api/auth_verify/${encodeURIComponent(this.module)}/pass`, {
            method: "POST",
            headers: { Authorization: `Bearer ${auth.accessToken}` }
        });
        if (!response.ok) {
            throw new Error(`Home Assistant answered ${response.status}`);
        }
        return response.json();
    }
}

const passKeepers = new Map();

function getPassKeeper(module) {
    if (!passKeepers.has(module)) {
        passKeepers.set(module, new PassKeeper(module));
    }
    return passKeepers.get(module);
}

/**
 * Returns why the pass cookie cannot reach the page at this URL, or undefined if it can.
 * The cookie needs https, and goes only to the host name that Home Assistant is opened
 * at and its subdomains.
 */
function findAddressProblem(url) {
    let page;
    try {
        page = new URL(url, location.href);
    }
    catch {
        return undefined;  // Not an address problem
    }
    if (page.protocol !== "https:" && page.protocol !== "http:") {
        return undefined;
    }

    // Browsers also allow the cookie over http on localhost
    const isLocal = /(^|\.)localhost$/.test(page.hostname);
    if (!window.isSecureContext) {
        return `Home Assistant is open at ${location.origin}, which does not use https. `
            + `This panel only works when Home Assistant is opened at an https address.`;
    }
    if (page.protocol !== "https:" && !isLocal) {
        return `This panel's page, ${page.origin}, does not use https. Change the card's url to an https address.`;
    }

    // Browsers do not share cookies with the subdomains of a name without a dot
    const host = location.hostname;
    if (page.hostname !== host && !(host.includes(".") && page.hostname.endsWith("." + host))) {
        return `Home Assistant is open at ${host}, but this panel's page is at ${page.hostname}. `
            + `This panel only works when Home Assistant is opened at a full domain name that ${page.hostname} is a subdomain of.`;
    }
    return undefined;
}

// Older versions kept the user's Home Assistant token in this cookie
document.cookie = `haatc=; path=/; domain=.${location.hostname}; Max-Age=0; Secure; SameSite=None`;

export class HomeAssistantAuthCard extends LitElement {

    static get properties() {
        return {
            hass: undefined,
            config: undefined,
            url: undefined,
            error: undefined,
            css: undefined,
            _ready: { state: true }
        };
    }

    constructor() {
        // always call super() first
        super();

        this.url = "";
        this.error = undefined;
        this.css = undefined;
        this._ready = false;
        this._keeper = undefined;
    }

    async setConfig(config) {
        this.config = config;
        this.url = this.config.url;
        this.css = this.config.css;

        if (this.isConnected) {
            this._usePass();
        }
    }

    connectedCallback() {
        super.connectedCallback();
        if (this.config) {
            this._usePass();
        }
    }

    disconnectedCallback() {
        super.disconnectedCallback();
        this._keeper?.remove(this);
        this._keeper = undefined;
    }

    _usePass() {
        const module = this.config.module;
        const problem = module
            ? findAddressProblem(this.config.url)
            : "This card has no module set. Set it to the name of a module in Home Assistant's auth_verify configuration.";
        if (problem) {
            this._keeper?.remove(this);
            this._keeper = undefined;
            this.error = problem;
            return;
        }

        const keeper = getPassKeeper(module);
        if (keeper !== this._keeper) {
            this._keeper?.remove(this);
            this._ready = false;
            this.error = undefined;
            this._keeper = keeper;
            keeper.add(this);
        }
    }

    // Called by PassKeeper when a valid pass is in place
    async passReady(reload) {
        this.error = undefined;
        if (reload) {
            // Take the iframe out and put it back, which loads its page again
            this._ready = false;
            await this.updateComplete;
        }
        this._ready = true;
    }

    // Called by PassKeeper when there is no valid pass
    passFailed(error) {
        this.error = "Error getting access from Home Assistant: " + error.message;
    }

    render() {
        if (this.error != undefined) {
            return html`
              <ha-alert alert-type="error">${this.error}</ha-alert>
            `;
        }

        if (!this._ready) {
            return html``;
        }

        return html`
              <iframe class="chart-frame" src="${this.url}" style="${this.css}"></iframe>
            `;
    }

    static get styles() {
        return css`
              .chart-frame {
                border: none; 
                margin: 0; 
                padding: 0;
                width: 100%;
                height: 100%;
              }      
            `;
    }
}

if (!customElements.get('ha-auth-card')) {
    customElements.define('ha-auth-card', HomeAssistantAuthCard);
}