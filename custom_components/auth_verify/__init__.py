from pathlib import Path

from homeassistant.components.http import StaticPathConfig
from homeassistant.core import HomeAssistant
from homeassistant.config_entries import ConfigEntry
from homeassistant.helpers.typing import ConfigType
from .auth_verify import AuthVerify
from .passes import AuthPass, PassStore

DOMAIN = "auth_verify"

CARD_URL = "/auth_verify/ha_auth_card.js"
CARD_PATH = Path(__file__).parent / "frontend" / "ha_auth_card.js"

async def async_setup(hass: HomeAssistant, config: dict):
    auth_verify_config = config.get(DOMAIN, [])
    
    store = PassStore(hass)
    hass.http.register_view(AuthVerify(hass, auth_verify_config, store))
    hass.http.register_view(AuthPass(store, auth_verify_config.get("modules", [])))
    
    # Serve the dashboard card from Home Assistant itself
    await hass.http.async_register_static_paths(
        [StaticPathConfig(CARD_URL, str(CARD_PATH), False)]
    )

    return True