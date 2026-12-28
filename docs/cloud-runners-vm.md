# On-demand VM Runners

This is the P2 design. For Task workspaces on a Docker host, see
[Manage Docker Runners](docker-runners.md).

## Pick the resource boundary

A container on the Netcup control host isolates files and makes the toolchain
repeatable. It uses the same physical CPU as the control process. Expect about
zero net host CPU offload. A Docker host on a separate machine or an on-demand
cloud VM gives the workload independent CPU and memory. Use the same Task
Session grants and Runner tools on both kinds of remote host.

## Minimal provider

1. Save a Task Runner reservation and a unique ownership marker before the
   provider call. Enforce the instance limit in the reservation transaction.
   Count provisioning, live, and deleting instances against this limit.
2. Start a VM from a selected image. Put `com.vaayne.dex.runner=<marker>` on
   the VM. Use the provider's idempotency key and record its instance ID.
3. Give cloud-init a short-lived, single-use enrollment code. Start the
   matching `dex-agent` on boot. It connects to Dex over outbound HTTPS.
   The VM needs no inbound SSH. Keep the enrollment code out of logs and
   clear the bootstrap data after use.
4. Wait for the paired agent before assigning a delivery Session. Reuse
   Task generation grants, workspace preparation, and the revocation path.
   Keep the provider API credential on the control host.
5. On each reconcile, compare saved reservations with provider inventory by
   marker and provider ID. Revoke enrollment before deletion. Keep a
   reservation until the provider confirms that the instance is gone.
   Report missing delivered workspaces to the Owner.
6. Set a hard maximum instance count and a hard maximum lifetime before
   provisioning. Use a provider-side expiry rule or independent reaper that
   runs when Dex is offline. A VM reaches expiry even during work or when
   idle detection fails. Give the Owner the expiry time before start.

## Measure net CPU offload

Use identical checkouts, image toolchains, dependency caches, resource
limits, and fixed inputs in all three cases. Install dependencies from the
checkout before the measured run. Use the same initial cache state for each
case. Provision and pair the Runner before each run, then measure these
commands from dispatch to settlement:

```sh
mkdir -p .local
mise run build web
mise run build dexoar
mise exec -- go build -o .local/benchmark-dex ./cmd/dex
mise exec -- go test -count=1 ./internal/db ./internal/runner/...
cd apps/web
mise exec -- bunx --no-install vp test run src/components/task-runner-fields.test.ts
```

Record the input revision and bootstrap time separately. For the concurrent
case, run two jobs from separate checkouts at that revision.

- Run on the Netcup host directly for the reference.
- Run in a rootless Docker container on the same Netcup host.
- Run on an independent Docker host or on-demand VM.

Measure host CPU seconds on Netcup across all cores over each run. Include the
control process, Docker, the agent, and build descendants. Measure a matching
idle window and subtract its CPU usage at the same duration. Record peak host
memory above idle and wall time for one job and for two concurrent jobs.
Record the remote host's CPU and peak memory separately. Repeat each case at
least three times and report the median and range. Run the cases in alternating
order and keep unrelated jobs off the hosts.

For each concurrency level, compute
`1 - (Netcup CPU seconds with remote execution / Netcup CPU seconds for the local reference)`.
Pass requires **at least 80% net Netcup host CPU offload**, with the same
successful job outcomes. Report peak memory and elapsed time with this
result. A same-host container is the isolation control for the experiment.
