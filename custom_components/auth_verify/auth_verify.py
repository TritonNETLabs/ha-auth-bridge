import logging
import ipaddress
from aiohttp import web
from homeassistant.components.http.view import HomeAssistantView
from homeassistant.core import HomeAssistant

from .passes import PassStore

# Initialize a logger for this component
_LOGGER = logging.getLogger(__name__)

PASS_HEADER = "X-Auth-Verify-Pass"


class AuthVerify(HomeAssistantView):
    url = "/api/auth_verify/{module}"  # Dynamic route with a path parameter
    name = "api:auth_verify"
    # Only a pass is accepted here, never a Home Assistant token. Home Assistant's own
    # login check is off so that a bad pass is not counted as a failed login from
    # Traefik, which could get Traefik's address banned.
    requires_auth = False

    def __init__(self, hass: HomeAssistant, config: dict, store: PassStore) -> None:
        self.hass = hass
        self.store = store
        self.trusted_subnet = ipaddress.ip_network(config.get("trusted_subnet"))
        self.modules = config.get("modules", [])

    async def get(self, request: web.Request, module: str):
        # Get the original client IP from the X-Forwarded-For header
        forwarded_for = request.headers.get("X-Forwarded-For")
        if forwarded_for:
            client_ip = forwarded_for.split(",")[0].strip()  # First IP in the list
            _LOGGER.debug(f"HA_AUTH_VERIFY: Original client IP from X-Forwarded-For: {client_ip}")
        else:
            # Fallback to peername if X-Forwarded-For is not present
            peername = request.transport.get_extra_info("peername")
            if not peername:
                _LOGGER.warning("HA_AUTH_VERIFY: Unable to get peername for request.")
                self.drop_connection(request)
            client_ip = peername[0]
            _LOGGER.debug(f"HA_AUTH_VERIFY: Client IP from peername: {client_ip}")

        # Check if the client IP is in the trusted subnet
        try:
            client_ip_obj = ipaddress.ip_address(client_ip)
            if client_ip_obj not in self.trusted_subnet:
                _LOGGER.warning(f"HA_AUTH_VERIFY: Unauthorized access attempt from IP: {client_ip}")
                self.drop_connection(request)
        except ValueError as e:
            _LOGGER.error(f"HA_AUTH_VERIFY: Invalid client IP: {client_ip}, Error: {e}")
            self.drop_connection(request)

        # Return the refusal instead of raising it, because Home Assistant counts a
        # raised HTTPUnauthorized as a failed login
        if not self.store.is_valid(request.headers.get(PASS_HEADER, ""), module):
            return web.json_response({"error": "invalid or expired pass"}, status=403)

        # Look up the email for the given module
        email = next((item["email"] for item in self.modules if item["module"] == module), None)
        if not email:
            return web.json_response({"error": f"module '{module}' not found"}, status=404)

        # Return the email as the response
        return web.json_response({"email": email}, status=200)

    def drop_connection(self, request):
        """
        Drops the connection by forcibly closing the transport.
        """
        transport = request.transport
        if transport:
            _LOGGER.debug("HA_AUTH_VERIFY: Dropping connection.")
            transport.close()
        raise ConnectionResetError("Connection dropped")
