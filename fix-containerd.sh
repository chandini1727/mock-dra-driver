#!/bin/sh
sed -i 's/runtime_type = io.containerd.runsc.v1/runtime_type = "io.containerd.runsc.v1"/g' /etc/containerd/config.toml
sed -i 's/\[plugins.io.containerd.grpc.v1.cri.containerd.runtimes.runsc\]/\[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.runsc\]/g' /etc/containerd/config.toml
cat /etc/containerd/config.toml | tail -n 3
