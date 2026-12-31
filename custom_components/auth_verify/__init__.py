import ipaddress
from pathlib import Path

import voluptuous as vol

from homeassistant.components.http import StaticPathConfig
from homeassistant.core import HomeAssistant
from homeassistant.config_entries import ConfigEntry
from homeassistant.helpers.typing import ConfigType
from .auth_verify import AuthVerify
from .passes import AuthPass, PassStore

DOMAIN = "auth_verify"

FRONTEND_PATH = Path(__file__).parent / "frontend"
# The card, and the Lit library that it imports from the same folder
FRONTEND_FILES = ["ha_auth_card.js", "lit-core.min.js"]


def trusted_subnet(value):
    """Read trusted_subnet, or explain what is wrong with it.

    Anything but text is refused, because ipaddress also accepts numbers and would
    turn a mistake into some other subnet.
    """
    example = "Use the subnet that Traefik connects from, such as 10.0.0.0/8"
    if not isinstance(value, str) or not value.strip():
        raise vol.Invalid(f"trusted_subnet must be a subnet. {example}")

    value = value.strip()
    try:
        return ipaddress.ip_network(value)
    except ValueError:
        pass

    try:
        # The address has bits set after the prefix, as in 10.0.0.5/8
        suggestion = ipaddress.ip_network(value, strict=False)
    except ValueError:
        raise vol.Invalid(f"trusted_subnet '{value}' is not a valid subnet. {example}") from None
    raise vol.Invalid(
        f"trusted_subnet '{value}' is not the start of a subnet. "
        f"Use {suggestion} for the whole subnet, or {value.split('/')[0]} for that address only"
    )


# Home Assistant shows these errors in "Check configuration", and as a notification
# after a restart. It does not load the integration until they are corrected.
CONFIG_SCHEMA = vol.Schema(
    {
        DOMAIN: vol.Schema(
            {
                vol.Required(
                    "trusted_subnet",
                    msg="trusted_subnet is missing. Add the subnet that Traefik connects from, such as 10.0.0.0/8",
                ): trusted_subnet
            },
            extra=vol.ALLOW_EXTRA,
        )
    },
    extra=vol.ALLOW_EXTRA,
)

async def async_setup(hass: HomeAssistant, config: dict):
    auth_verify_config = config.get(DOMAIN, [])
    
    store = PassStore(hass)
    hass.http.register_view(AuthVerify(hass, auth_verify_config, store))
    hass.http.register_view(AuthPass(store, auth_verify_config.get("modules", [])))
    
    # Serve the dashboard card from Home Assistant itself
    await hass.http.async_register_static_paths(
        [StaticPathConfig(f"/auth_verify/{name}", str(FRONTEND_PATH / name), False) for name in FRONTEND_FILES]
    )

    return True