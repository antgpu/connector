#!/usr/bin/env python3
"""Fail on callable vulnerabilities, retaining reviewed daemon-only notices."""
import json
import subprocess
import sys

# These unreviewed reports mark every symbol in the monolithic Docker module.
# The connector embeds the HTTP client, never dockerd, its AuthZ middleware, or
# plugin installation. Keep the notices visible; host engines need independent
# patching. Do not extend this list to silence a new application vulnerability.
DAEMON_ONLY = {"GO-2026-4887", "GO-2026-4883"}

# GHSA-6m9p-4h64-m6vh affects the daemon's encrypted overlay driver.
# The legacy Moby advisory has no package scope. Only classify its client
# traces as host notices after checking the entire dependency graph.
def docker_client_only():
    packages = subprocess.check_output(["go", "list", "-deps", "./..."], text=True).splitlines()
    docker = [p.removeprefix("github.com/docker/docker/") for p in packages if p.startswith("github.com/docker/docker/")]
    return ("client" in docker and not any(p.startswith("github.com/moby/moby") for p in packages)
            and all(p in {"api", "client", "errdefs", "pkg/stdcopy"} or p.startswith("api/") for p in docker))


result = subprocess.run(["govulncheck", "-json", "./..."], capture_output=True, text=True)
if result.returncode not in (0, 3):
    sys.stderr.write(result.stderr)
    sys.exit(result.returncode or 1)

decoder = json.JSONDecoder()
remaining = result.stdout.lstrip()
client_only = docker_client_only()
blocked = set()
notices = set()
while remaining:
    record, end = decoder.raw_decode(remaining)
    remaining = remaining[end:].lstrip()
    finding = record.get("finding")
    if not finding:
        continue
    trace = finding.get("trace", [])
    if not trace or not trace[0].get("function"):
        continue  # govulncheck's non-callable package/module inventory
    vuln = finding["osv"]
    host_overlay = (vuln == "GO-2026-7067" and client_only
                    and trace[0].get("package", "").startswith("github.com/docker/docker/"))
    if (vuln in DAEMON_ONLY or host_overlay) and trace[0].get("module") == "github.com/moby/moby" and trace[0].get("version") == "v28.5.2+incompatible":
        notices.add(vuln)
    else:
        blocked.add(vuln)

for vuln in sorted(notices):
    print(f"Reviewed daemon-only notice: {vuln}; keep host Docker patched")
for vuln in sorted(blocked):
    print(f"Callable vulnerability: {vuln}", file=sys.stderr)
sys.exit(bool(blocked))
