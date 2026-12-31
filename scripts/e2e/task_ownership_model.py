"""Bounded task-status authorization model (advisory, not implementation proof)."""

from itertools import product

OWNER = ("alice", "actor", "acme")
PEER = ("bob", "actor", "acme")
OWNERS = (None, OWNER, PEER)
CALLERS = (("alice", "actor"), ("bob", "actor"), ("alice", "changed"), None)
EVENTS = ("running", "success", "failed", "duplicate", "lost")


def advance(record, event, fault):
    if event == "lost":
        return None
    if event == "duplicate" and fault == "duplicate_transfers":
        return PEER
    if event != "duplicate" and fault == "worker_invents":
        return OWNER
    return record


def disclose(record, caller, member, fault):
    if record is None:
        return fault == "legacy_allowed" and caller is not None and member
    user, actor, _ = record
    return (
        caller is not None
        and (caller[0] == user or fault == "ignore_subject")
        and (caller[1] == actor or fault == "ignore_actor")
        and (member or fault == "ignore_membership")
    )


def verify(fault=None):
    checked = 0
    for initial, events in product(OWNERS, product(EVENTS, repeat=3)):
        record = initial
        expected = initial
        for event in events:
            record = advance(record, event, fault)
            if event == "lost":
                expected = None
            if record != expected:
                raise AssertionError((fault, initial, events, "ownership changed"))
            for caller, member in product(CALLERS, (False, True)):
                allowed = disclose(record, caller, member, fault)
                safety = (
                    expected is not None
                    and caller == expected[:2]
                    and member
                )
                if allowed != safety:
                    raise AssertionError((fault, initial, events, caller, member))
                checked += 1
    return checked


if __name__ == "__main__":
    count = verify()
    faults = (
        "duplicate_transfers",
        "worker_invents",
        "legacy_allowed",
        "ignore_subject",
        "ignore_actor",
        "ignore_membership",
    )
    for fault in faults:
        try:
            verify(fault)
        except AssertionError:
            continue
        raise AssertionError(f"model did not detect {fault}")
    print(f"TASK_OWNERSHIP_MODEL_OK cases={count} detected_faults={len(faults)}")
