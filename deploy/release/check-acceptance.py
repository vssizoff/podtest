"""Reject a passing go test process that omitted any required scenario."""
import json
import sys

required = {"TestStandardSubmissionExecution", "TestLuaSubmissionExecution", "TestProtectedQueueRoles"}
passed = set()
with open(sys.argv[1], encoding="utf-8") as report:
    for line in report:
        event = json.loads(line)
        if event.get("Package") != "podtest/internal/judging":
            continue
        action = event.get("Action")
        if action in {"skip", "fail"}:
            sys.exit(f"Acceptance cannot {action}: {event.get('Test', 'package')}")
        if action == "pass":
            passed.add(event.get("Test"))
if missing := (required | {None}) - passed:
    sys.exit(f"Missing passing result for {', '.join(sorted(x or 'package' for x in missing))}")
