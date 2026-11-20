package edge

import (
	"context"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"

	"picus/internal/edgeproto"
)

// The Kubernetes Container Runtime Interface over the runtime's unix socket, as containerd and
// CRI-O serve it (k8s.io/cri-api, runtime.v1.RuntimeService over gRPC without TLS). Three
// read-only calls:
//
//	Version           the runtime's name ("containerd", "cri-o")
//	ListContainers    id, name, image id, state, labels
//	ContainerStatus   image reference and StartedAt (verbose off); a container whose status fails
//	                  keeps the image id and a nil StartedAt
//
// CRI does not tell port mappings, so Ports stays nil.

func criRuntimeName(ctx context.Context, socket string) (string, error) {
	conn, err := grpc.NewClient(
		"unix://"+socket,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20)),
	)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	version, err := runtimeapi.NewRuntimeServiceClient(conn).Version(ctx, &runtimeapi.VersionRequest{})
	if err != nil {
		return "", err
	}
	return strings.ToLower(version.RuntimeName), nil
}

// criContainers lists the containers of the CRI runtime behind socket.
func criContainers(ctx context.Context, socket string) ([]edgeproto.Container, error) {
	conn, err := grpc.NewClient(
		"unix://"+socket,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20)),
	)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	client := runtimeapi.NewRuntimeServiceClient(conn)
	version, err := client.Version(ctx, &runtimeapi.VersionRequest{})
	if err != nil {
		return nil, err
	}
	response, err := client.ListContainers(ctx, &runtimeapi.ListContainersRequest{})
	if err != nil {
		return nil, err
	}
	runtimeName := strings.ToLower(version.RuntimeName)
	list := make([]edgeproto.Container, 0, len(response.Containers))
	for _, item := range response.Containers {
		name, ok := item.Labels["io.kubernetes.container.name"]
		if !ok {
			name = item.GetMetadata().GetName()
		}
		image := item.GetImage().GetImage()
		if image == "" {
			image = item.ImageRef
		}
		state := "unknown"
		switch item.State {
		case runtimeapi.ContainerState_CONTAINER_RUNNING:
			state = "running"
		case runtimeapi.ContainerState_CONTAINER_CREATED:
			state = "created"
		case runtimeapi.ContainerState_CONTAINER_EXITED:
			state = "exited"
		}
		list = append(list, edgeproto.Container{
			ID: item.Id, Name: name, Image: image, Runtime: runtimeName, State: state,
			Pod: item.Labels["io.kubernetes.pod.name"], Namespace: item.Labels["io.kubernetes.pod.namespace"],
		})
	}
	sortContainers(list)
	for i := 0; i < len(list) && i < edgeproto.MaxContainers; i++ {
		if ctx.Err() != nil {
			break
		}
		response, err := client.ContainerStatus(ctx, &runtimeapi.ContainerStatusRequest{ContainerId: list[i].ID})
		if err != nil {
			continue
		}
		// The list names an image by its id; the status carries the reference it was started from.
		if image := response.GetStatus().GetImage().GetImage(); image != "" {
			list[i].Image = image
		}
		if nanos := response.GetStatus().GetStartedAt(); nanos > 0 {
			startedAt := time.Unix(0, nanos).UTC()
			list[i].StartedAt = &startedAt
		}
	}
	return list, nil
}
