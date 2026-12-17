"""Only stable machine codes cross the request boundary."""

import re
from http import HTTPStatus
from typing import NoReturn


class PowerXError(Exception):
    def __init__(self, code: str, status: int = 500):
        if (
            not isinstance(code, str)
            or not re.fullmatch(r"PX_[A-Z][A-Z0-9_]{0,62}", code)
            or type(status) is not int
            or status < 400
            or status not in HTTPStatus._value2member_map_
        ):
            code, status = "PX_ERROR_INVALID", 500
        self.code = code
        self.status = status
        super().__init__(code)


def require(test: object, code: str = "PX_CONFIG_INVALID", status: int = 500) -> None:
    if not test:
        raise PowerXError(code, status)


def deny(code: str = "PX_FORBIDDEN", status: int = 403) -> NoReturn:
    raise PowerXError(code, status)


class Secret:
    """Explicit unwrapping avoids leaking values in object and exception representations."""

    __slots__ = ("_value",)

    def __init__(self, value: str) -> None:
        require(
            isinstance(value, str) and value.strip() and "\x00" not in value, "PX_SECRET_MISSING"
        )
        self._value = value

    def __deepcopy__(self, memo):
        # dataclasses.asdict must keep secrets opaque too.
        return self

    def __repr__(self) -> str:
        return "Secret(***)"

    def reveal(self) -> str:
        return self._value
