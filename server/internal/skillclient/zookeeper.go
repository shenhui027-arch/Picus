package skillclient

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"

	"picus/internal/skilltool"
)

type zooKeeperDriver struct{}

func init() { Register(zooKeeperDriver{}) }

func (zooKeeperDriver) Protocol() string { return skilltool.ProtocolZooKeeper }

func (zooKeeperDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	component := t.Component
	if component == "" {
		component = skilltool.ProtocolZooKeeper
	}
	if err := checkCall(component, call); err != nil {
		return err
	}
	return zooKeeperWord(ctx, t, call.Request.FourLetter, out)
}

func (driver zooKeeperDriver) Probe(ctx context.Context, t *Target) (string, error) {
	version, err := driver.Version(ctx, t)
	if err != nil {
		return "", err
	}
	return probeSummary(t, "srvr 有应答", "ZooKeeper", version), nil
}

func (zooKeeperDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	// srvr is a fixed read-only four-letter command and runs on the deadline-bound Dialer.
	var output strings.Builder
	if err := zooKeeperWord(ctx, t, "srvr", &output); err != nil {
		return Detected{}, err
	}
	for line := range strings.SplitSeq(output.String(), "\n") {
		if version, ok := strings.CutPrefix(line, "Zookeeper version:"); ok {
			return Detected{Raw: strings.TrimSpace(version)}, nil
		}
	}
	return Detected{}, Errorf(KindServer, "srvr response has no ZooKeeper version")
}

func zooKeeperWord(ctx context.Context, t *Target, word string, out io.Writer) error {
	conn, err := t.Dialer.DialContext(ctx, "tcp", t.Endpoints[0])
	if err != nil {
		return t.failure(ctx, err, KindConnect)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, word); err != nil {
		return t.failure(ctx, err, KindProtocol)
	}
	reader := bufio.NewReader(conn)
	first, err := reader.ReadSlice('\n')
	if strings.Contains(string(first), "is not executed because it is not in the whitelist") {
		return Errorf(KindServer, "四字命令被节点白名单拒绝。节点可能只开放了 srvr，可以登记 zookeeper-admin 连接改用 AdminServer")
	}
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return outputError(t, ctx, err)
	}
	if err := finishOutput(out, first); err != nil {
		return outputError(t, ctx, err)
	}
	_, err = io.Copy(out, reader)
	return outputError(t, ctx, err)
}
