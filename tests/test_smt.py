"""Sparse Merkle tree: incremental hashing equals a fresh build."""

from __future__ import annotations

import random

from arne import smt


def test_incremental_matches_rebuild() -> None:
    """Random sets, overwrites, and deletes give the same root and proofs as a
    tree built from scratch. The root is consensus."""
    rng = random.Random(7)
    tree = smt.Tree()
    keys = [f"k/{i}" for i in range(200)]
    for step in range(1500):
        key = rng.choice(keys)
        if rng.randrange(3) == 0:
            tree.delete(key)
        else:
            tree.set(key, bytes([rng.randrange(256), step % 256]))
        if step % 50:
            continue
        fresh = smt.Tree()
        fresh.load(tree.snapshot())
        assert tree.state_root() == fresh.state_root(), step
        probe = rng.choice(keys)
        assert tree.prove(probe) == fresh.prove(probe), step
        tree.prove(probe).verify(tree.state_root())
    for key in keys:
        tree.delete(key)
    assert tree.state_root() == smt.EMPTY
