"""Declarative template validation, immutability, and lifecycle effects."""

from __future__ import annotations

import pytest

from arne import templates

ESCROW = templates.Params(
    payer="alice",
    payee="bob",
    arbiter="carol",
    asset="ARCE",
    amount=100,
    timeout=50,
)
INVOICE = templates.Params(
    payer="alice",
    payee="issuer",
    asset="ARCE",
    amount=20,
    due=100,
    reference="INV-1",
)


def test_identifier_is_deterministic_and_scoped() -> None:
    first = templates.identifier("arne:devnet", "escrow", ESCROW)
    second = templates.identifier("arne:devnet", "escrow", ESCROW)
    assert first == second
    assert first.startswith("template:")
    assert len(first) == len("template:") + 40
    assert templates.identifier("arne:mainnet", "escrow", ESCROW) != first


def test_escrow_release_effects() -> None:
    template, created = templates.new("arne:devnet", "escrow", ESCROW, 0)
    assert template.locked == 100
    assert created.transfers == [
        templates.Transfer("alice", template.id, "ARCE", 100)
    ]
    effects = template.apply(templates.Action("release", "carol", 0))
    assert effects.transfers == [
        templates.Transfer(template.id, "bob", "ARCE", 100)
    ]
    assert effects.events == [templates.Event("released", "carol", 0, 100)]
    assert template.status == "done"
    assert template.locked == 0


def test_escrow_early_release_rejected() -> None:
    template, _ = templates.new("arne:devnet", "escrow", ESCROW, 0)
    with pytest.raises(templates.TemplateError) as info:
        template.apply(templates.Action("release", "bob", 49))
    assert info.value.code == templates.ERR_UNAUTHORIZED
    assert template.status == "open"


def test_parameters_are_immutable() -> None:
    template, _ = templates.new("arne:devnet", "escrow", ESCROW, 0)
    template.update({})
    with pytest.raises(templates.TemplateError) as info:
        template.update({"asset": "USDC"})
    assert info.value.code == templates.ERR_IMMUTABLE


def test_invoice_pays_once_before_due() -> None:
    template, created = templates.new("arne:devnet", "invoice", INVOICE, 0)
    assert created.transfers == []
    template.apply(templates.Action("pay", "alice", 100))
    with pytest.raises(templates.TemplateError) as info:
        template.apply(templates.Action("pay", "alice", 100))
    assert info.value.code == templates.ERR_FINISHED


@pytest.mark.parametrize(
    "kind, params",
    [
        ("pledge", templates.Params()),
        ("escrow", templates.Params(payer="a", payee="b", asset="A", amount=1, timeout=1)),
        (
            "multisig",
            templates.Params(
                payer="a", payee="b", asset="A", amount=1,
                owners=("x", "y"), threshold=3,
            ),
        ),
        (
            "invoice",
            templates.Params(
                payer="a", payee="b", asset="A", amount=1, due=1,
                reference="bad ref",
            ),
        ),
    ],
)
def test_invalid_parameters_rejected(kind: str, params: templates.Params) -> None:
    with pytest.raises(templates.TemplateError) as info:
        templates.new("arne:devnet", kind, params, 0)
    assert info.value.code in (templates.ERR_KIND, templates.ERR_PARAMS)
