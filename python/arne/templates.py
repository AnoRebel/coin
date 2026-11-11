"""Declarative templates for common team and payment workflows.

Mirrors internal/templates. A template is configured once with typed
parameters, its parameters are immutable, and actions produce ledger transfers
and events. Escrow, multisig, and conditional templates lock the principal on
creation; subscription, payroll, and invoice templates move funds per action.
"""

from __future__ import annotations

import hashlib
from dataclasses import dataclass, field

from . import cbor

ERR_NETWORK = "missing_network"
ERR_KIND = "unknown_template"
ERR_PARAMS = "invalid_params"
ERR_IMMUTABLE = "immutable"
ERR_FINISHED = "finished"
ERR_UNAUTHORIZED = "unauthorized"
ERR_LIMIT = "limit_exceeded"
ERR_DUPLICATE = "duplicate_action"
ERR_NOT_APPROVED = "not_approved"
ERR_ACTION = "unknown_action"
ERR_EXPIRED = "expired"

DOMAIN = "arne-template-v1"

KINDS = ("escrow", "subscription", "payroll", "multisig", "invoice", "conditional")


class TemplateError(Exception):
    def __init__(self, code: str, message: str = "") -> None:
        super().__init__(code)
        self.code = code
        self.message = message


@dataclass(frozen=True)
class Recipient:
    payee: str = ""
    amount: int = 0


@dataclass(frozen=True)
class Params:
    payer: str = ""
    payee: str = ""
    arbiter: str = ""
    attestor: str = ""
    asset: str = ""
    amount: int = 0
    timeout: int = 0
    period: int = 0
    periods: int = 0
    due: int = 0
    owners: tuple[str, ...] = ()
    threshold: int = 0
    recipients: tuple[Recipient, ...] = ()
    reference: str = ""


@dataclass(frozen=True)
class Action:
    name: str
    actor: str
    height: int


@dataclass(frozen=True)
class Transfer:
    from_: str
    to: str
    asset: str
    amount: int

    def to_dict(self) -> dict[str, object]:
        return {
            "from": self.from_,
            "to": self.to,
            "asset": self.asset,
            "amount": self.amount,
        }


@dataclass(frozen=True)
class Event:
    type: str
    actor: str
    height: int
    amount: int = 0
    count: int = 0

    def to_dict(self) -> dict[str, object]:
        item: dict[str, object] = {
            "type": self.type,
            "actor": self.actor,
            "height": self.height,
        }
        if self.amount:
            item["amount"] = self.amount
        if self.count:
            item["count"] = self.count
        return item


@dataclass
class Effects:
    transfers: list[Transfer] = field(default_factory=list)
    events: list[Event] = field(default_factory=list)

    def to_dict(self) -> dict[str, list[dict[str, object]]]:
        result: dict[str, list[dict[str, object]]] = {}
        if self.transfers:
            result["transfers"] = [transfer.to_dict() for transfer in self.transfers]
        if self.events:
            result["events"] = [event.to_dict() for event in self.events]
        return result


ALLOWED: dict[str, frozenset[str]] = {
    "escrow": frozenset({"payer", "payee", "arbiter", "asset", "amount", "timeout"}),
    "subscription": frozenset({"payer", "payee", "asset", "amount", "period", "periods"}),
    "payroll": frozenset({"payer", "asset", "period", "periods", "recipients"}),
    "multisig": frozenset({"payer", "payee", "asset", "amount", "owners", "threshold"}),
    "invoice": frozenset({"payer", "payee", "asset", "amount", "due", "reference"}),
    "conditional": frozenset({"payer", "payee", "attestor", "asset", "amount", "due"}),
}


def _field_set(params: Params) -> set[str]:
    set_fields: set[str] = set()
    for name in (
        "payer", "payee", "arbiter", "attestor", "asset", "amount", "timeout",
        "period", "periods", "due", "owners", "threshold", "recipients", "reference",
    ):
        if getattr(params, name):
            set_fields.add(name)
    return set_fields


def validate(kind: str, params: Params) -> None:
    allowed = ALLOWED.get(kind)
    if allowed is None:
        raise TemplateError(ERR_KIND)
    if _field_set(params) - allowed:
        raise TemplateError(ERR_PARAMS)
    if kind in ("escrow", "subscription", "conditional"):
        if not params.payer or not params.payee or not params.asset or not params.amount:
            raise TemplateError(ERR_PARAMS)
    if kind == "escrow":
        if not params.arbiter or not params.timeout:
            raise TemplateError(ERR_PARAMS)
    elif kind == "subscription":
        if not params.period or not params.periods:
            raise TemplateError(ERR_PARAMS)
    elif kind == "payroll":
        if (
            not params.payer
            or not params.asset
            or not params.period
            or not params.periods
            or not params.recipients
        ):
            raise TemplateError(ERR_PARAMS)
        seen: set[str] = set()
        for recipient in params.recipients:
            if not recipient.payee or not recipient.amount or recipient.payee in seen:
                raise TemplateError(ERR_PARAMS)
            seen.add(recipient.payee)
    elif kind == "multisig":
        if (
            not params.payer
            or not params.payee
            or not params.asset
            or not params.amount
            or not params.threshold
            or not params.owners
            or params.threshold > len(params.owners)
        ):
            raise TemplateError(ERR_PARAMS)
        if len(set(params.owners)) != len(params.owners):
            raise TemplateError(ERR_PARAMS)
        if any(not owner for owner in params.owners):
            raise TemplateError(ERR_PARAMS)
    elif kind == "invoice":
        if (
            not params.payer
            or not params.payee
            or not params.asset
            or not params.amount
            or not params.due
            or not _valid_reference(params.reference)
        ):
            raise TemplateError(ERR_PARAMS)
    elif kind == "conditional":
        if not params.attestor or not params.due:
            raise TemplateError(ERR_PARAMS)


def _valid_reference(reference: str) -> bool:
    if not 1 <= len(reference) <= 64:
        return False
    return all(
        c.isascii() and (c.isalnum() or c in "_-") for c in reference
    )


def _param_value(params: Params) -> dict[str, object]:
    value: dict[str, object] = {}
    for name in (
        "payer", "payee", "arbiter", "attestor", "asset", "amount", "timeout",
        "period", "periods", "due", "threshold", "reference",
    ):
        item = getattr(params, name)
        if item:
            value[name] = item
    if params.owners:
        value["owners"] = list(params.owners)
    if params.recipients:
        value["recipients"] = [
            {"payee": recipient.payee, "amount": recipient.amount}
            for recipient in params.recipients
        ]
    return value


def identifier(network: str, kind: str, params: Params) -> str:
    raw = cbor.encode(
        {"v": 1, "network": network, "kind": kind, "params": _param_value(params)}
    )
    digest = hashlib.sha256(DOMAIN.encode() + b"\x00" + raw).hexdigest()
    return "template:" + digest[:40]


@dataclass
class Template:
    id: str
    network: str
    kind: str
    params: Params
    status: str = "open"
    locked: int = 0
    start: int = 0
    charged: int = 0
    rounds: int = 0
    approvals: list[str] = field(default_factory=list)

    def update(self, changes: dict[str, object] | None) -> None:
        if not changes:
            return
        raise TemplateError(ERR_IMMUTABLE)

    def apply(self, action: Action) -> Effects:
        if not action.actor:
            raise TemplateError(ERR_UNAUTHORIZED)
        if self.status != "open":
            raise TemplateError(ERR_FINISHED)
        handler = {
            "escrow": self._escrow,
            "subscription": self._subscription,
            "payroll": self._payroll,
            "multisig": self._multisig,
            "invoice": self._invoice,
            "conditional": self._conditional,
        }.get(self.kind)
        if handler is None:
            raise TemplateError(ERR_KIND)
        return handler(action)

    def _escrow(self, action: Action) -> Effects:
        p = self.params
        if action.name == "release":
            allowed = (
                action.actor in (p.payer, p.arbiter)
                or (action.actor == p.payee and action.height >= p.timeout)
            )
            if not allowed:
                raise TemplateError(ERR_UNAUTHORIZED)
            return self._payout("released", action, p.payee)
        if action.name == "refund":
            allowed = action.actor == p.arbiter or (
                action.actor == p.payer and action.height >= p.timeout
            )
            if not allowed:
                raise TemplateError(ERR_UNAUTHORIZED)
            return self._payout("refunded", action, p.payer)
        raise TemplateError(ERR_ACTION)

    def _payout(self, event: str, action: Action, to: str) -> Effects:
        self.status = "done"
        self.locked = 0
        return Effects(
            transfers=[Transfer(self.id, to, self.params.asset, self.params.amount)],
            events=[Event(event, action.actor, action.height, self.params.amount)],
        )

    def _subscription(self, action: Action) -> Effects:
        p = self.params
        if action.name == "cancel":
            if action.actor != p.payer:
                raise TemplateError(ERR_UNAUTHORIZED)
            self.status = "cancelled"
            return Effects(events=[Event("cancelled", action.actor, action.height)])
        if action.name != "charge":
            raise TemplateError(ERR_ACTION)
        if action.actor != p.payee:
            raise TemplateError(ERR_UNAUTHORIZED)
        if self.charged >= p.periods or action.height < self.start + self.charged * p.period:
            raise TemplateError(ERR_LIMIT)
        self.charged += 1
        if self.charged == p.periods:
            self.status = "done"
        return Effects(
            transfers=[Transfer(p.payer, p.payee, p.asset, p.amount)],
            events=[Event("charged", action.actor, action.height, p.amount, self.charged)],
        )

    def _payroll(self, action: Action) -> Effects:
        p = self.params
        if action.name == "cancel":
            if action.actor != p.payer:
                raise TemplateError(ERR_UNAUTHORIZED)
            self.status = "cancelled"
            return Effects(events=[Event("cancelled", action.actor, action.height)])
        if action.name != "run":
            raise TemplateError(ERR_ACTION)
        if action.actor != p.payer:
            raise TemplateError(ERR_UNAUTHORIZED)
        if self.rounds >= p.periods or action.height < self.start + self.rounds * p.period:
            raise TemplateError(ERR_LIMIT)
        transfers = [
            Transfer(p.payer, recipient.payee, p.asset, recipient.amount)
            for recipient in p.recipients
        ]
        total = sum(recipient.amount for recipient in p.recipients)
        self.rounds += 1
        if self.rounds == p.periods:
            self.status = "done"
        return Effects(
            transfers=transfers,
            events=[Event("paid", action.actor, action.height, total, len(p.recipients))],
        )

    def _multisig(self, action: Action) -> Effects:
        p = self.params
        if action.name == "approve":
            if action.actor not in p.owners:
                raise TemplateError(ERR_UNAUTHORIZED)
            if action.actor in self.approvals:
                raise TemplateError(ERR_DUPLICATE)
            self.approvals.append(action.actor)
            if len(self.approvals) < p.threshold:
                return Effects(
                    events=[
                        Event("approved", action.actor, action.height, 0, len(self.approvals))
                    ]
                )
            return self._payout("released", action, p.payee)
        if action.name == "revoke":
            if action.actor not in p.owners:
                raise TemplateError(ERR_UNAUTHORIZED)
            if action.actor not in self.approvals:
                raise TemplateError(ERR_NOT_APPROVED)
            self.approvals.remove(action.actor)
            return Effects(
                events=[
                    Event("revoked", action.actor, action.height, 0, len(self.approvals))
                ]
            )
        raise TemplateError(ERR_ACTION)

    def _invoice(self, action: Action) -> Effects:
        p = self.params
        if action.name == "pay":
            if action.actor != p.payer:
                raise TemplateError(ERR_UNAUTHORIZED)
            if action.height > p.due:
                raise TemplateError(ERR_EXPIRED)
            self.status = "done"
            return Effects(
                transfers=[Transfer(p.payer, p.payee, p.asset, p.amount)],
                events=[Event("paid", action.actor, action.height, p.amount)],
            )
        if action.name == "cancel":
            if action.actor != p.payee:
                raise TemplateError(ERR_UNAUTHORIZED)
            self.status = "done"
            return Effects(events=[Event("cancelled", action.actor, action.height)])
        if action.name == "expire":
            if action.height <= p.due:
                raise TemplateError(ERR_EXPIRED)
            self.status = "done"
            return Effects(events=[Event("expired", action.actor, action.height)])
        raise TemplateError(ERR_ACTION)

    def _conditional(self, action: Action) -> Effects:
        p = self.params
        if action.name == "release":
            if action.actor != p.attestor:
                raise TemplateError(ERR_UNAUTHORIZED)
            return self._payout("released", action, p.payee)
        if action.name == "refund":
            if action.actor != p.payer or action.height < p.due:
                raise TemplateError(ERR_UNAUTHORIZED)
            return self._payout("refunded", action, p.payer)
        raise TemplateError(ERR_ACTION)


def new(
    network: str, kind: str, params: Params, height: int
) -> tuple[Template, Effects]:
    if not network.strip():
        raise TemplateError(ERR_NETWORK)
    validate(kind, params)
    template = Template(
        id=identifier(network, kind, params),
        network=network,
        kind=kind,
        params=params,
        start=height,
    )
    effects = Effects(events=[Event("created", "", height)])
    if kind in ("escrow", "multisig", "conditional"):
        template.locked = params.amount
        effects.transfers.append(
            Transfer(params.payer, template.id, params.asset, params.amount)
        )
    return template, effects
