# Comprehensive Guide: DRA-Gated gVisor Restore from S3 Checkpoints

This document is a "Zero-to-Hero" guide to setting up a local testing environment from scratch on a Windows host. It performs a complete Proof of Concept (PoC) of the Dynamic Resource Allocation (DRA) gating mechanism for restoring gVisor sandboxes from S3 checkpoint objects.

All source code, YAML manifests, and PowerShell setup scripts required for this PoC have been created in your local workspace.

---

## 1. Automated Cluster Initialization

First, we will use a PowerShell script to spin up a Kind cluster, install gVisor into the worker node, and inject the correct containerd v4 configurations.

The script is located here: [setup_kind_gvisor_dra.ps1](file:///C:/Users/HAI/.gemini/antigravity-ide/brain/be57472d-3611-4713-b971-6f35ce45f4cb/setup_kind_gvisor_dra.ps1)

Run the script in PowerShell:
```powershell
.\setup_kind_gvisor_dra.ps1
```

---

## 2. DRA Driver Source Code

The DRA driver source code is located here: [main.go](file:///c:/tmp/mock-dra-driver/main.go)

This code simulates the `NodePrepareResources` step by faking an S3 download and writing dummy image files to the host path.

---

## 3. Compile and Run the DRA Driver

In your PowerShell terminal, navigate to the `mock-dra-driver` directory and compile the binary for Linux, then copy it into the Kind worker node.

```powershell
# 1. Initialize Go Module
go mod init mock-dra-driver
go get k8s.io/kubelet@v0.35.4
go get k8s.io/api@v0.35.4
go get k8s.io/client-go@v0.35.4
go get google.golang.org/grpc
go mod tidy

# 2. Cross-compile for Linux (required because Kind nodes run Linux)
$env:GOOS="linux"
$env:GOARCH="amd64"
go build -o mock-dra-driver main.go

# 3. Copy the compiled binary into the worker node container
docker cp mock-dra-driver gvisor-dra-poc-worker:/usr/local/bin/mock-dra-driver

# 4. Copy the Kubernetes admin credentials so the driver can query the API server
docker exec gvisor-dra-poc-worker mkdir -p /root/.kube
docker exec gvisor-dra-poc-control-plane cat /etc/kubernetes/admin.conf | docker exec -i gvisor-dra-poc-worker sh -c "cat > /root/.kube/config"
docker exec gvisor-dra-poc-worker sed -i 's/127.0.0.1/gvisor-dra-poc-control-plane/g' /root/.kube/config

# 5. Run the driver in the foreground
docker exec -it gvisor-dra-poc-worker /usr/local/bin/mock-dra-driver
```

---

## 4. Kubernetes Manifests

Open a new PowerShell tab to apply the YAML files defining the DRA resources and the test pod.

### 4.1 System Manifests (DeviceClass & ResourceSlice)
The system manifests are located here: [system-manifests.yaml](file:///c:/tmp/mock-dra-driver/system-manifests.yaml)

Apply it:
```powershell
kubectl apply -f system-manifests.yaml --context kind-gvisor-dra-poc
```

### 4.2 Test Pod & Claim (ResourceClaimTemplate)
The test pod and claim template are located here: [restore-pod.yaml](file:///c:/tmp/mock-dra-driver/restore-pod.yaml)

---

## 5. Test Execution

### Test A: Verify Successful Prepare & Restore Flow

Apply the test pod:
```powershell
kubectl apply -f restore-pod.yaml --context kind-gvisor-dra-poc
```

Observe the state transitions:
```powershell
kubectl get pods -w --context kind-gvisor-dra-poc
```

**Expected Result:**
1. The Pod enters `ContainerCreating`.
2. The mock driver terminal prints `NodePrepareResources called...` and writes the dummy files to the host.
3. Kubelet invokes the `gvisor` RuntimeClass via containerd.
4. The Pod successfully transitions to `Running` (before `runsc` eventually crashes due to reading our "dummy" image files, which proves the handoff was successful).

### Test B: Verify Gating & Error Handling (Simulated Failure)

Stop the driver in the worker node terminal (`Ctrl+C`), then restart it with failure mode enabled:
```powershell
docker exec -it -e FAIL_PREPARE=true gvisor-dra-poc-worker /usr/local/bin/mock-dra-driver
```

Clean up and recreate the Pod:
```powershell
kubectl delete -f restore-pod.yaml --context kind-gvisor-dra-poc
kubectl apply -f restore-pod.yaml --context kind-gvisor-dra-poc
```

Observe the stall:
```powershell
kubectl describe pod gvisor-restore-pod --context kind-gvisor-dra-poc
```
**Expected Result:** The pod remains stuck in `ContainerCreating`. Kubelet logs `Failed to prepare dynamic resources` and retries with backoff. The `gvisor` runtime is never invoked, proving perfect strict ordering.

### Test C: Verify Capacity Scheduling Fit

Edit `restore-pod.yaml` and change the `checkpoint_bytes` request from `10Gi` to `120Gi` (which exceeds the node's `100Gi` capacity).

Apply the changes:
```powershell
kubectl delete -f restore-pod.yaml --context kind-gvisor-dra-poc
kubectl apply -f restore-pod.yaml --context kind-gvisor-dra-poc
```

Observe scheduling:
```powershell
kubectl describe pod gvisor-restore-pod --context kind-gvisor-dra-poc
```
**Expected Result:** The pod stays in `Pending` state. The scheduler logs `0/2 nodes are available: 1 Insufficient checkpoint_bytes`, proving native Kubernetes capacity scheduling works.
