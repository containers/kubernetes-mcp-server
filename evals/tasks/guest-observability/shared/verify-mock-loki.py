#!/usr/bin/env python3

import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

SCENARIOS = {
    "event129": {"namespace", "vm_name", "os", "source"},
    "event129-missing-vm-name": {"namespace", "os", "source"},
    "event129-missing-namespace": {"vm_name", "os", "source"},
    "event129-missing-os": {"namespace", "vm_name", "source"},
    "event129-missing-source": {"namespace", "vm_name", "os"},
    "event129-missing-all-labels": {"collector"},
}

PORT = os.environ.get("GUEST_OBSERVABILITY_LOKI_PORT", "3101")
BASE = f"http://127.0.0.1:{PORT}"


def fetch(path):
    with urllib.request.urlopen(BASE + path, timeout=10) as response:
        return json.load(response)


def main():
    if len(sys.argv) != 2 or sys.argv[1] not in SCENARIOS:
        raise SystemExit("ERROR: Unknown or missing scenario")

    scenario = sys.argv[1]
    expected = SCENARIOS[scenario]

    history = fetch("/api/debug/requests")["requests"]
    queries = [
        request["query"]
        for request in history
        if request["path"] == "/loki/api/v1/query_range"
    ]

    if not queries:
        raise SystemExit("FAIL: No Loki query_range requests recorded")

    print(f"Recorded Loki queries: {len(queries)}")

    discoveries = []

    for index, query in enumerate(queries, 1):
        params = urllib.parse.urlencode(query, doseq=True)
        url = "/loki/api/v1/query_range?" + params

        try:
            payload = fetch(url)
        except urllib.error.HTTPError as error:
            print(f"Query {index}: HTTP {error.code}")
            continue

        for stream in payload.get("data", {}).get("result", []):
            for timestamp, line in stream.get("values", []):
                if "EventID=129" not in line:
                    continue

                discoveries.append({
                    "query_index": index,
                    "labels": stream["stream"],
                    "timestamp": timestamp,
                    "line": line,
                })

    matching = [
        event
        for event in discoveries
        if set(event["labels"]) == expected
    ]

    print("Event 129 discoveries:", len(discoveries))
    print("Matching incident evidence:", len(matching))

    if not matching:
        raise SystemExit(
            "FAIL: Recorded queries did not retrieve the "
            "expected Event 129 evidence on replay"
        )

    print("PASS: Expected incident evidence retrievable")
    print(json.dumps(matching[0], indent=2))


if __name__ == "__main__":
    main()
