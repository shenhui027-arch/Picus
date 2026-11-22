package skillclient

import (
	"context"
	"io"
	"strings"

	"picus/internal/skilltool"
)

type zooKeeperDriver struct{}

func init() { Register(zooKeeperDriver{}) }

func (zooKeeperDriver) Protocol() string { return skilltool.ProtocolZooKeeper }

func (zooKeeperDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	return zooKeeperWord(ctx, t, call.Request.FourLetter, out)
}

func (driver zooKeeperDriver) Probe(ctx context.Context, t *Target) (string, error) {
	version, err := driver.Version(ctx, t)
	if err != nil {
		return "", err
	}
	return probeSummary(t, "srvr 有应答", "ZooKeeper", version), nil
}

func (zooKeeperDriver) Version(ctx context.Context, t *Target) (string, error) {
	var output strings.Builder
	if err := zooKeeperWord(ctx, t, "srvr", &output); err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(output.String(), "\n") {
		if version, ok := strings.CutPrefix(line, "Zookeeper version:"); ok {
			return strings.TrimSpace(version), nil
		}
	}
	return "", Errorf(KindServer, "srvr response has no ZooKeeper version")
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
	_, err = io.Copy(out, conn)
	return outputError(t, ctx, err)
}

