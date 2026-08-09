package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"google.golang.org/grpc"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	// Kubelet plugin registration API
	registerapi "k8s.io/kubelet/pkg/apis/pluginregistration/v1"
	// DRA Node plugin API
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

const (
	driverName       = "checkpoint.neev.io"
	pluginSocketPath = "/var/lib/kubelet/plugins/checkpoint.neev.io/plugin.sock"
	registrySocket   = "/var/lib/kubelet/plugins_registry/checkpoint-driver-reg.sock"
	scratchRoot      = "/var/lib/checkpoint-scratch"
)

type Driver struct {
	registerapi.UnimplementedRegistrationServer
	drapb.UnimplementedDRAPluginServer
	clientset *kubernetes.Clientset
}

func main() {
	fmt.Println("Starting Mock Checkpoint DRA Driver...")

	config, err := rest.InClusterConfig()
	if err != nil {
		kubeconfig := filepath.Join(os.Getenv("USERPROFILE"), ".kube", "config")
		if os.Getenv("KUBECONFIG") != "" {
			kubeconfig = os.Getenv("KUBECONFIG")
		}
		config, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			fmt.Printf("Warning: Failed to load kubernetes config: %v. Claim lookup will fail.\n", err)
		}
	}

	var clientset *kubernetes.Clientset
	if config != nil {
		clientset, err = kubernetes.NewForConfig(config)
		if err != nil {
			fmt.Printf("Failed to create kubernetes clientset: %v\n", err)
		}
	}

	driver := &Driver{clientset: clientset}

	os.MkdirAll(filepath.Dir(pluginSocketPath), 0755)
	os.Remove(pluginSocketPath)

	draListener, err := net.Listen("unix", pluginSocketPath)
	if err != nil {
		fmt.Printf("Failed to listen on DRA socket: %v\n", err)
		os.Exit(1)
	}

	draServer := grpc.NewServer()
	drapb.RegisterDRAPluginServer(draServer, driver)
	go func() {
		if err := draServer.Serve(draListener); err != nil {
			fmt.Printf("DRA Server stopped: %v\n", err)
		}
	}()
	fmt.Printf("DRA gRPC plugin listening on %s\n", pluginSocketPath)

	os.MkdirAll(filepath.Dir(registrySocket), 0755)
	os.Remove(registrySocket)

	regListener, err := net.Listen("unix", registrySocket)
	if err != nil {
		fmt.Printf("Failed to listen on registration socket: %v\n", err)
		os.Exit(1)
	}

	regServer := grpc.NewServer()
	registerapi.RegisterRegistrationServer(regServer, driver)
	go func() {
		if err := regServer.Serve(regListener); err != nil {
			fmt.Printf("Registration Server stopped: %v\n", err)
		}
	}()
	fmt.Printf("Plugin registration listening on %s\n", registrySocket)

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	fmt.Println("Shutting down servers...")
	regServer.GracefulStop()
	draServer.GracefulStop()
	os.Remove(pluginSocketPath)
	os.Remove(registrySocket)
}

func (d *Driver) GetInfo(ctx context.Context, req *registerapi.InfoRequest) (*registerapi.PluginInfo, error) {
	fmt.Println("GetInfo called by kubelet")
	return &registerapi.PluginInfo{
		Type:              registerapi.DRAPlugin,
		Name:              driverName,
		Endpoint:          pluginSocketPath,
		SupportedVersions: []string{"v1.DRAPlugin"},
	}, nil
}

func (d *Driver) NotifyRegistrationStatus(ctx context.Context, status *registerapi.RegistrationStatus) (*registerapi.RegistrationStatusResponse, error) {
	if status.PluginRegistered {
		fmt.Println("Plugin successfully registered with Kubelet")
	} else {
		fmt.Printf("Plugin registration failed: %s\n", status.Error)
	}
	return &registerapi.RegistrationStatusResponse{}, nil
}

func (d *Driver) NodePrepareResources(ctx context.Context, req *drapb.NodePrepareResourcesRequest) (*drapb.NodePrepareResourcesResponse, error) {
	fmt.Printf("NodePrepareResources called with %d claims\n", len(req.Claims))
	resClaims := make(map[string]*drapb.NodePrepareResourceResponse)

	for _, claim := range req.Claims {
		fmt.Printf("Preparing ResourceClaim: Name=%s, Namespace=%s, UID=%s\n", claim.Name, claim.Namespace, claim.Uid)

		if os.Getenv("FAIL_PREPARE") == "true" {
			fmt.Println("[Fail Mode] Simulating S3 download timeout/error")
			resClaims[claim.Uid] = &drapb.NodePrepareResourceResponse{
				Error: "Simulated S3 checkpoint download failure",
			}
			continue
		}

		var restoreID, objectRef string
		if d.clientset != nil {
			rc, err := d.clientset.ResourceV1().ResourceClaims(claim.Namespace).Get(ctx, claim.Name, metav1.GetOptions{})
			if err != nil {
				fmt.Printf("Failed to get ResourceClaim %s/%s from API: %v\n", claim.Namespace, claim.Name, err)
			} else {
				for _, config := range rc.Spec.Devices.Config {
					if config.Opaque != nil && config.Opaque.Driver == driverName {
						var params struct {
							RestoreID string `json:"restoreId"`
							ObjectRef string `json:"objectRef"`
						}
						if err := json.Unmarshal(config.Opaque.Parameters.Raw, &params); err == nil {
							restoreID = params.RestoreID
							objectRef = params.ObjectRef
						}
					}
				}
			}
		}

		if restoreID == "" {
			restoreID = "rst-poc-default"
		}
		if objectRef == "" {
			objectRef = "s3://neev-checkpoints/rst-poc-default.tar.gz"
		}

		fmt.Printf("Checkpoint Info: RestoreID=%s, ObjectRef=%s\n", restoreID, objectRef)
		fmt.Println("Simulating S3 checkpoint download and decompression...")
		time.Sleep(3 * time.Second) // Simulate download latency

		stagingDir := filepath.Join(scratchRoot, fmt.Sprintf(".staging-%s", restoreID))
		finalDir := filepath.Join(scratchRoot, restoreID, "checkpoint")

		os.MkdirAll(stagingDir, 0755)
		os.WriteFile(filepath.Join(stagingDir, "checkpoint.img"), []byte("dummy image"), 0644)
		os.WriteFile(filepath.Join(stagingDir, "pages.img"), []byte("dummy pages"), 0644)

		os.MkdirAll(filepath.Dir(finalDir), 0755)
		os.RemoveAll(finalDir)
		if err := os.Rename(stagingDir, finalDir); err != nil {
			fmt.Printf("Failed atomic rename: %v\n", err)
			resClaims[claim.Uid] = &drapb.NodePrepareResourceResponse{
				Error: fmt.Sprintf("Failed to finalize staging checkpoint: %v", err),
			}
			continue
		}

		fmt.Printf("Checkpoint successfully staged at host path: %s\n", finalDir)
		resClaims[claim.Uid] = &drapb.NodePrepareResourceResponse{
			Devices: nil, // Empty CDI list; we only mount files
		}
	}

	return &drapb.NodePrepareResourcesResponse{Claims: resClaims}, nil
}

func (d *Driver) NodeUnprepareResources(ctx context.Context, req *drapb.NodeUnprepareResourcesRequest) (*drapb.NodeUnprepareResourcesResponse, error) {
	fmt.Printf("NodeUnprepareResources called with %d claims\n", len(req.Claims))
	resClaims := make(map[string]*drapb.NodeUnprepareResourceResponse)

	for _, claim := range req.Claims {
		fmt.Printf("Unpreparing ResourceClaim: %s\n", claim.Name)
		resClaims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{}
	}

	return &drapb.NodeUnprepareResourcesResponse{Claims: resClaims}, nil
}
