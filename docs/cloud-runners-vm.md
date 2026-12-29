# Task Runners on remote hosts

A Task Runner gives a delivery and its authorized review Sessions a temporary workspace. The same Task contract supports these placement options.

| Placement                              | Work moved off the control host                                                                                                | Capacity                                                                                  |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------- |
| Rootless Docker on the control machine | The container isolates execution. Its CPU, memory, disk, and network load remain on the same machine.                          | The control machine supplies capacity.                                                    |
| Rootless Docker on remote hosts        | The remote host runs the container, tools, builds, and tests. Dex retains scheduling, control data, and the Runner connection. | Dex chooses the online configured host with the fewest creating and ready Docker Runners. |
| On-demand cloud VM (future)            | A provider could allocate a dedicated machine for the Task and run the outbound agent there.                                   | Provider quotas, startup time, cleanup, and cost need separate validation.                |

The lease references `runners(id)`. Each provider can use the same Task, generation, and Session grant contract. Docker uses its existing lifecycle records. A future VM provider would own VM allocation and cleanup while using the same lease and Session boundary.

To measure net offload, run the same Task, dataset, and concurrency on the same machine and then on remote hosts. Record elapsed time, build and test results, control-host CPU time, peak memory, disk I/O, and network bytes. Include container startup, output transfer, idle capacity, and cleanup. Record these measurements on the remote hosts as well so a faster control host does not hide a slower Task or excess resource use.
