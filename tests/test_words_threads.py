"""The word list must be complete for every thread that uses it first."""

import sys
import threading

from arne import keys

PHRASE = "abandon " * 11 + "about"


def test_first_use_from_many_threads():
    errors = []

    def use(barrier):
        barrier.wait()
        try:
            keys.validate_mnemonic(PHRASE)
        except keys.MnemonicError as e:
            errors.append(e)

    interval = sys.getswitchinterval()
    sys.setswitchinterval(1e-6)
    try:
        for _ in range(20):
            keys._WORDS, keys._INDEX = None, {}
            barrier = threading.Barrier(8)
            threads = [threading.Thread(target=use, args=(barrier,)) for _ in range(8)]
            for t in threads:
                t.start()
            for t in threads:
                t.join()
    finally:
        sys.setswitchinterval(interval)
    assert not errors
