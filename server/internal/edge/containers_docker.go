package edge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

// The Docker Engine API over the runtime's unix socket, as Docker and Podman serve it. Plain
// net/http with a unix dialer: three fixed GET requests do not justify the Docker client module.
//
//	GET /version                 which engine this is ("docker", or "podman" when a component says so)
//	GET /containers/json?all=1   names, image, state, published ports, labels
//	GET /containers/{id}/json    State.StartedAt, HostConfig.NetworkMode, NetworkSettings.Networks;
//	                             a container whose inspect fails keeps them unset
//
// Of the list's labels only the picus.* and conventional naming ones are kept (keptLabels). A network's aliases are its
// Aliases and, from API 1.44 on, DNSNames, without duplicates and without the ones that are a
// prefix of the container's id (the short id every container gets); networks are sorted by name.
//
// Every response body is read through a size limit.

// dockerContainers lists the containers of the Docker-compatible engine behind socket. The pause
// containers Kubernetes keeps per pod (label io.kubernetes.docker.type=podsandbox) are left out.
func dockerContainers(ctx context.Context, socket string) ([]edgeproto.Container, error) {
	client := newDockerClient(socket)
	defer client.CloseIdleConnections()
	runtimeName, err := dockerEngineName(ctx, client)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/json?all=1", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%d /containers/json?all=1", resp.StatusCode)
	}
	body := &io.LimitedReader{R: resp.Body, N: (64 << 20) + 1}
	dec := json.NewDecoder(body)
	token, err := dec.Token()
	if err == nil && token != json.Delim('[') {
		err = fmt.Errorf("expected container list")
	}
	list := []edgeproto.Container{}
	for err == nil && dec.More() {
		var item struct {
			ID    string   `json:"Id"`
			Names []string `json:"Names"`
			Image string   `json:"Image"`
			State string   `json:"State"`
			Ports []struct {
				IP          string `json:"IP"`
				PrivatePort uint16 `json:"PrivatePort"`
				PublicPort  uint16 `json:"PublicPort"`
				Type        string `json:"Type"`
			} `json:"Ports"`
			Labels map[string]string `json:"Labels"`
		}
		if err = dec.Decode(&item); err != nil {
			break
		}
		if item.Labels["io.kubernetes.docker.type"] == "podsandbox" {
			continue
		}
		var name string
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}
		if containerName, ok := item.Labels["io.kubernetes.container.name"]; ok {
			name = containerName
		}
		state := item.State
		switch state {
		case "running", "created", "exited", "paused", "restarting", "dead":
		case "removing":
			state = "dead"
		default:
			state = "unknown"
		}
		ports := make([]edgeproto.ContainerPort, len(item.Ports))
		for i, p := range item.Ports {
			ports[i] = edgeproto.ContainerPort{
				Protocol: p.Type, HostIP: p.IP, HostPort: p.PublicPort, ContainerPort: p.PrivatePort,
			}
		}
		list = append(list, edgeproto.Container{
			ID: item.ID, Name: name, Image: item.Image, Runtime: runtimeName, State: state,
			Ports: ports, Pod: item.Labels["io.kubernetes.pod.name"], Namespace: item.Labels["io.kubernetes.pod.namespace"],
			Labels: keptLabels(item.Labels),
		})
	}
	if err == nil {
		_, err = dec.Token()
	}
	if err == nil {
		_, err = io.Copy(io.Discard, body)
	}
	if body.N == 0 {
		return nil, fmt.Errorf("容器列表超过 64 MiB")
	}
	if err != nil {
		return nil, err
	}
	sortContainers(list)
	self, _ := os.Hostname()
	for i := 0; i < len(list) && i < edgeproto.MaxContainers; i++ {
		if ctx.Err() != nil {
			break
		}
		var detail struct {
			State struct {
				StartedAt string `json:"StartedAt"`
			} `json:"State"`
			Config struct {
				Hostname string `json:"Hostname"`
			} `json:"Config"`
			HostConfig struct {
				NetworkMode string `json:"NetworkMode"`
			} `json:"HostConfig"`
			NetworkSettings struct {
				Networks map[string]struct {
					IPAddress         string   `json:"IPAddress"`
					GlobalIPv6Address string   `json:"GlobalIPv6Address"`
					Aliases           []string `json:"Aliases"`
					DNSNames          []string `json:"DNSNames"`
				} `json:"Networks"`
			} `json:"NetworkSettings"`
		}
		if err := dockerGet(ctx, client, "/containers/"+url.PathEscape(list[i].ID)+"/json", &detail); err != nil {
			continue
		}
		if startedAt, err := time.Parse(time.RFC3339Nano, detail.State.StartedAt); err == nil && !startedAt.IsZero() {
			list[i].StartedAt = &startedAt
		}
		list[i].Hostname = ownHostname(detail.Config.Hostname, list[i].ID, self)
		list[i].NetworkMode = detail.HostConfig.NetworkMode
		networks := detail.NetworkSettings.Networks
		names := make([]string, 0, len(networks))
		for name := range networks {
			names = append(names, name)
		}
		sort.Strings(names)
		id := strings.ToLower(list[i].ID)
		for _, name := range names {
			network := networks[name]
			entry := edgeproto.ContainerNetwork{Name: name, IP: network.IPAddress, IPv6: network.GlobalIPv6Address}
			seen := map[string]bool{}
			for _, aliases := range [][]string{network.Aliases, network.DNSNames} {
				for _, alias := range aliases {
					if alias == "" || seen[alias] || strings.HasPrefix(id, strings.ToLower(alias)) {
						continue
					}
					seen[alias] = true
					entry.Aliases = append(entry.Aliases, alias)
				}
			}
			list[i].Networks = append(list[i].Networks, entry)
		}
	}
	return list, nil
}

// ownHostname is a container's host name when it is one of its own: not the short id every
// container gets by default, and not this machine's name, which a container on the host's network
// shares with every process of the host.
func ownHostname(hostname, id, machine string) string {
	label := func(s string) string {
		first, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(s)), ".")
		return first
	}
	h := strings.ToLower(strings.TrimSpace(hostname))
	if h == "" || strings.HasPrefix(strings.ToLower(id), h) || label(h) == label(machine) {
		return ""
	}
	return h
}

func dockerRuntimeName(ctx context.Context, socket string) (string, error) {
	client := newDockerClient(socket)
	defer client.CloseIdleConnections()
	return dockerEngineName(ctx, client)
}

func dockerEngineName(ctx context.Context, client *http.Client) (string, error) {
	var version struct {
		Components []struct {
			Name string `json:"Name"`
		} `json:"Components"`
	}
	if err := dockerGet(ctx, client, "/version", &version); err != nil {
		return "", err
	}
	for _, component := range version.Components {
		if component.Name == "Podman Engine" {
			return "podman", nil
		}
	}
	return "docker", nil
}

func newDockerClient(socket string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func dockerGet(ctx context.Context, client *http.Client, path string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%d %s", resp.StatusCode, path)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result)
}
