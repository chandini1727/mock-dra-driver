# setup_kind_gvisor_dra.ps1
# Script to automate Kind + gVisor + DRA local setup on Windows (using Docker Desktop)

$BinDir = "$HOME\bin"
if (!(Test-Path $BinDir)) {
    New-Item -ItemType Directory -Force -Path $BinDir
}

# Add BinDir to PATH for the current session
$env:Path += ";$BinDir"

# Function to download binary
function Install-Binary($Name, $Url, $Dest) {
    if (!(Get-Command $Name -ErrorAction SilentlyContinue)) {
        Write-Host "Installing $Name..." -ForegroundColor Cyan
        Invoke-WebRequest -Uri $Url -OutFile $Dest
        Write-Host "$Name installed to $Dest." -ForegroundColor Green
    } else {
        Write-Host "$Name is already installed." -ForegroundColor Green
    }
}

# 1. Download kubectl (using stable v1.30.0 for compatibility)
Install-Binary "kubectl" "https://dl.k8s.io/release/v1.30.0/bin/windows/amd64/kubectl.exe" "$BinDir\kubectl.exe"

# 2. Download kind (using stable v0.23.0)
Install-Binary "kind" "https://github.com/kubernetes-sigs/kind/releases/download/v0.23.0/kind-windows-amd64.exe" "$BinDir\kind.exe"

# 3. Verify Docker is running
Write-Host "Checking if Docker is running..." -ForegroundColor Cyan
& docker ps > $null
if ($LASTEXITCODE -ne 0) {
    Write-Error "Docker is not running. Please start Docker Desktop and run this script again."
    exit 1
}
Write-Host "Docker is running." -ForegroundColor Green

# 4. Create Kind Config
$KindConfig = @"
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
featureGates:
  DynamicResourceAllocation: true
nodes:
- role: control-plane
- role: worker
  extraMounts:
  - hostPath: C:\tmp\checkpoint-scratch
    containerPath: /var/lib/checkpoint-scratch
"@
$KindConfigPath = "$PWD\kind-config-poc.yaml"
Set-Content -Path $KindConfigPath -Value $KindConfig

# Create tmp folder on host
if (!(Test-Path "C:\tmp\checkpoint-scratch")) {
    New-Item -ItemType Directory -Force -Path "C:\tmp\checkpoint-scratch"
}

# 5. Spin up Kind Cluster (using a unique name to avoid conflicts)
Write-Host "Creating Kind Cluster 'gvisor-dra-poc'..." -ForegroundColor Cyan
& kind create cluster --name gvisor-dra-poc --config $KindConfigPath
if ($LASTEXITCODE -ne 0) {
    Write-Error "Failed to create Kind cluster."
    exit 1
}

# 6. Configure gVisor (runsc) inside the Kind Worker container
Write-Host "Configuring gVisor inside the Kind worker node 'gvisor-dra-poc-worker'..." -ForegroundColor Cyan

# Install runsc via apt to gracefully handle all dependencies and the shim
$AptCmd = "apt-get update && apt-get install -y curl gnupg && curl -fsSL https://gvisor.dev/archive.key | gpg --dearmor -o /usr/share/keyrings/gvisor-archive-keyring.gpg && echo 'deb [arch=amd64 signed-by=/usr/share/keyrings/gvisor-archive-keyring.gpg] https://storage.googleapis.com/gvisor/releases release main' > /etc/apt/sources.list.d/gvisor.list && apt-get update && apt-get install -y runsc"
& docker exec gvisor-dra-poc-worker sh -c $AptCmd

# Inject the modern containerd v4 config drop-in
# We use the conf.d drop-in folder instead of appending to config.toml to avoid strict parsing errors
$ContainerdRunscConfig = @"
[plugins.`"io.containerd.cri.v1.runtime`".containerd.runtimes.runsc]
  runtime_type = `"io.containerd.runsc.v1`"
"@
Set-Content -Path "$PWD\runsc.toml" -Value $ContainerdRunscConfig

& docker exec gvisor-dra-poc-worker mkdir -p /etc/containerd/conf.d
& docker cp "$PWD\runsc.toml" gvisor-dra-poc-worker:/etc/containerd/conf.d/runsc.toml

# Restart containerd inside the Kind worker node
& docker exec gvisor-dra-poc-worker systemctl restart containerd
Write-Host "gVisor configured and containerd restarted inside gvisor-dra-poc-worker." -ForegroundColor Green

# 7. Apply RuntimeClass in Kubernetes
$RuntimeClassYaml = @"
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
"@
$RuntimeClassPath = "$PWD\gvisor-runtimeclass.yaml"
Set-Content -Path $RuntimeClassPath -Value $RuntimeClassYaml
& kubectl apply -f $RuntimeClassPath --context kind-gvisor-dra-poc

Write-Host "Local cluster setup is complete!" -ForegroundColor Cyan
Write-Host "Next Steps:" -ForegroundColor Cyan
Write-Host "1. Build the driver: go build -o mock-dra-driver main.go" -ForegroundColor Yellow
Write-Host "2. Run driver inside gvisor-dra-poc-worker (see instructions in guide)." -ForegroundColor Yellow
