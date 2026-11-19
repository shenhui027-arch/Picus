package edge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"

	"picus/internal/edgeproto"
)

var errSkillProgramNotFound = errors.New("container program not found")

// execInContainer runs argv inside a local container as its default user, without credentials.
func execInContainer(ctx context.Context, cfg ContainerConfig, container string, argv []string, timeout time.Duration, out *cappedBuffer) (int, bool, error) {
	if !cfg.Enabled {
		return -1, false, reasonError{edgeproto.ReasonNotGranted, "containers_disabled"}
	}
	socket := theHost().ContainerSocket(cfg)
	if socket == "" {
		return -1, false, reasonError{edgeproto.ReasonMissingDependency, "runtime_not_found"}
	}
	info, err := os.Stat(socket)
	switch {
	case errors.Is(err, os.ErrPermission):
		return -1, false, reasonError{edgeproto.ReasonPermissionDenied, "container runtime socket is inaccessible"}
	case err != nil || info.Mode()&os.ModeSocket == 0:
		return -1, false, reasonError{edgeproto.ReasonMissingDependency, "runtime_not_found"}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var list []edgeproto.Container
	api, _, runErr := runtimeName(ctx, "", socket)
	if runErr == nil {
		if api == "docker" {
			list, runErr = dockerContainers(ctx, socket)
		} else {
			list, runErr = criContainers(ctx, socket)
		}
	}
	if ctx.Err() != nil {
		return -1, errors.Is(ctx.Err(), context.DeadlineExceeded), nil
	}
	if runErr != nil {
		return -1, false, reasonError{edgeproto.ReasonTemporaryFailure, "container runtime could not list containers"}
	}

	var target edgeproto.Container
	ambiguous := false
	for _, c := range list {
		if c.ID == "" {
			continue
		}
		if container == c.ID {
			target, ambiguous = c, false
			break
		}
		if c.State != "running" {
			continue
		}
		if container == c.Name ||
			len(container) >= 12 && strings.HasPrefix(c.ID, container) ||
			c.Pod != "" && (container == c.Pod+"/"+c.Name ||
				c.Namespace != "" && container == c.Namespace+"/"+c.Pod+"/"+c.Name) {
			if target.ID != "" && target.ID != c.ID {
				ambiguous = true
			}
			target = c
		}
	}
	if ambiguous {
		return -1, false, reasonError{edgeproto.ReasonNotApplicable, "container_ambiguous"}
	}
	if target.State != "running" || skillOwnContainer(target.ID) {
		return -1, false, reasonError{edgeproto.ReasonNotApplicable, "container_not_found"}
	}

	var exit int
	if api == "docker" {
		exit, runErr = skillDockerExec(ctx, socket, target.ID, argv, out)
	} else {
		exit, runErr = skillCRIExec(ctx, socket, target.ID, argv, timeout, out)
	}
	if ctx.Err() != nil || status.Code(runErr) == codes.DeadlineExceeded {
		return -1, ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded), nil
	}
	if runErr == nil && (exit == exitCannotRun || exit == exitNotFound) && !out.truncated && len(out.buf) <= 512 {
		msg := bytes.ToLower(out.buf)
		if bytes.Contains(msg, []byte("not found")) || bytes.Contains(msg, []byte("no such file")) {
			runErr = errSkillProgramNotFound
		}
	}
	if errors.Is(runErr, errSkillProgramNotFound) {
		out.buf = out.buf[:0]
		out.truncated = false
	}
	return exit, false, runErr
}

func skillDockerExec(ctx context.Context, socket, id string, argv []string, out *cappedBuffer) (int, error) {
	client := newDockerClient(socket)
	defer client.CloseIdleConnections()
	post := func(path string, data any, upgrade bool) (*http.Response, error) {
		body, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if upgrade {
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "tcp")
		}
		return client.Do(req)
	}
	runtimeFailure := reasonError{edgeproto.ReasonTemporaryFailure, "container runtime exec failed"}
	checkExecError := func(body io.Reader) error {
		raw, _ := io.ReadAll(io.LimitReader(body, 32<<10))
		msg := strings.ToLower(string(raw))
		if strings.Contains(msg, "executable file not found") || strings.Contains(msg, "no such file or directory") {
			return errSkillProgramNotFound
		}
		return runtimeFailure
	}

	resp, err := post("/containers/"+url.PathEscape(id)+"/exec", struct {
		AttachStdout bool
		AttachStderr bool
		Tty          bool
		Cmd          []string
	}{AttachStdout: true, AttachStderr: true, Cmd: argv}, false)
	if err != nil {
		return -1, runtimeFailure
	}
	if resp.StatusCode != http.StatusCreated {
		defer resp.Body.Close()
		return -1, runtimeFailure
	}
	var created struct{ ID string }
	err = json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&created)
	resp.Body.Close()
	if err != nil || created.ID == "" {
		return -1, runtimeFailure
	}

	execPath := "/exec/" + url.PathEscape(created.ID)
	resp, err = post(execPath+"/start", struct {
		Detach bool
		Tty    bool
	}{}, true)
	if err != nil {
		return -1, runtimeFailure
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSwitchingProtocols {
		return -1, checkExecError(resp.Body)
	}
	// A switched connection is handed to the caller and must also be closed on cancellation.
	stop := context.AfterFunc(ctx, func() { resp.Body.Close() })
	defer stop()
	var header [8]byte
	for {
		if _, err := io.ReadFull(resp.Body, header[:]); err != nil {
			if err == io.EOF {
				break
			}
			return -1, runtimeFailure
		}
		size := int64(binary.BigEndian.Uint32(header[4:]))
		if header[0] == 3 {
			if len(out.buf) == 0 {
				return -1, checkExecError(io.LimitReader(resp.Body, size))
			}
			return -1, runtimeFailure
		}
		if header[0] != 1 && header[0] != 2 {
			return -1, runtimeFailure
		}
		if _, err := io.CopyN(out, resp.Body, size); err != nil {
			return -1, runtimeFailure
		}
	}

	for {
		var state struct {
			Running  bool
			ExitCode *int
		}
		if err := dockerGet(ctx, client, execPath+"/json", &state); err != nil {
			return -1, runtimeFailure
		}
		if !state.Running {
			if state.ExitCode == nil {
				return -1, runtimeFailure
			}
			return *state.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return -1, runtimeFailure
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func skillCRIExec(ctx context.Context, socket, id string, argv []string, timeout time.Duration, out *cappedBuffer) (int, error) {
	runtimeFailure := reasonError{edgeproto.ReasonTemporaryFailure, "container runtime exec failed"}
	conn, err := grpc.NewClient(
		"unix://"+socket,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20)),
	)
	if err != nil {
		return -1, runtimeFailure
	}
	defer conn.Close()
	result, err := runtimeapi.NewRuntimeServiceClient(conn).ExecSync(ctx, &runtimeapi.ExecSyncRequest{
		ContainerId: id,
		Cmd:         argv,
		Timeout:     int64(timeout / time.Second),
	})
	if err != nil {
		switch status.Code(err) {
		case codes.Internal, codes.Unknown, codes.NotFound:
			msg := strings.ToLower(status.Convert(err).Message())
			startFailed := strings.Contains(msg, "start exec") || strings.Contains(msg, "start container process") ||
				strings.Contains(msg, "starting container process") || strings.HasPrefix(msg, "exec:")
			if strings.Contains(msg, "executable file not found") ||
				startFailed && strings.Contains(msg, "no such file or directory") {
				return -1, errSkillProgramNotFound
			}
		}
		return -1, err
	}
	exit := int(result.ExitCode)
	out.Write(result.Stdout)
	out.Write(result.Stderr)
	return exit, nil
}
