"""Short-lived passes that let a browser open one module, which is one embedded app.

A pass is a random string. It is not a Home Assistant token, so it cannot be
used to sign in to Home Assistant.
"""

from dataclasses import dataclass
import logging
import secrets
import time

from aiohttp import web
from homeassistant.components.http.const import KEY_HASS_REFRESH_TOKEN_ID
from homeassistant.components.http.view import HomeAssistantView
from homeassistant.core import HomeAssistant

_LOGGER = logging.getLogger(__name__)

PASS_LIFETIME = 600  # Seconds

# The Traefik plugin builds the same name from the last part of its
# verificationEndpoint.
COOKIE_PREFIX = "ha_auth_pass_"


@dataclass(frozen=True)
class _Pass:
    module: str
    refresh_token_id: str
    expires_at: float


class PassStore:
    """Passes issued since Home Assistant started. They are never saved to disk."""

    def __init__(self, hass: HomeAssistant) -> None:
        self.hass = hass
        # Changes on every start, so that open dashboards can tell their passes were lost
        self.instance = secrets.token_hex(8)
        self._passes: dict[str, _Pass] = {}

    def issue(self, module: str, refresh_token_id: str) -> str:
        now = time.monotonic()
        self._passes = {k: p for k, p in self._passes.items() if p.expires_at > now}

        value = secrets.token_urlsafe(32)
        self._passes[value] = _Pass(module, refresh_token_id, now + PASS_LIFETIME)
        return value

    def is_valid(self, value: str, module: str) -> bool:
        issued = self._passes.get(value)
        if issued is None or issued.module != module or issued.expires_at <= time.monotonic():
            return False

        # Stop accepting the pass once its user logs out, or is disabled or deleted
        refresh_token = self.hass.auth.async_get_refresh_token(issued.refresh_token_id)
        return refresh_token is not None and refresh_token.user.is_active


class AuthPass(HomeAssistantView):
    """Gives a signed-in user a pass, as a cookie that scripts cannot read."""

    url = "/api/auth_verify/{module}/pass"
    name = "api:auth_verify:pass"
    # Home Assistant checks the login, and refuses local-only users from outside
    requires_auth = True

    def __init__(self, store: PassStore, modules: list[dict]) -> None:
        self.store = store
        self.modules = {item["module"] for item in modules}

    async def post(self, request: web.Request, module: str):
        if module not in self.modules:
            return web.json_response({"error": f"module '{module}' not found"}, status=404)

        refresh_token_id = request.get(KEY_HASS_REFRESH_TOKEN_ID)
        if not refresh_token_id:
            return web.json_response({"error": "a user login is required"}, status=403)

        response = web.json_response(
            {"expires_in": PASS_LIFETIME, "instance": self.store.instance},
            headers={"Cache-Control": "no-store"},
        )
        # The domain also covers subdomains, so app.ha.example.com receives the
        # cookie when Home Assistant is opened at ha.example.com.
        response.set_cookie(
            COOKIE_PREFIX + module,
            self.store.issue(module, refresh_token_id),
            domain=request.url.host,
            path="/",
            max_age=PASS_LIFETIME,
            secure=True,
            httponly=True,
            samesite="Strict",
        )
        return response
