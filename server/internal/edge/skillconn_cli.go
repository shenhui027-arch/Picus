package edge

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"picus/internal/skillclient"
	"picus/internal/skilltool"
)

// ConnectionsCommand manages the connections file: picus-edge connections <add|test|list|remove>.
const ConnectionsCommand = "connections"

const connectionNameError = "连接名只能用小写字母、数字和 . _ -，以字母或数字开头，最长 64 个字符"

// RunConnections runs one connections subcommand on file and returns the exit code: 0 done, 1 failed
// (including a connection that did not pass its test), 2 usage. Nothing it prints holds a password.
func RunConnections(args []string, file string, stdin *os.File, stdout, stderr io.Writer) int {
	usage := fmt.Sprintf(`用法：
  picus-edge connections add <名字> --component <组件> --address <host:port> [--user <用户>] [--password-stdin | --password-file <路径>] [--database <库>] [--status-path <nginx 路径> | --stats-uri <HAProxy URI>] [--context-path <Web 前缀>] [--client-config <路径>] [--tls verify|skip-verify|disable] [--ca-file <路径>] [--scripts]
  picus-edge connections test [<名字> | --component docker|keepalived]
  picus-edge connections list
  picus-edge connections remove <名字>
组件：%s；技能自带的脚本工具用的组件名也可以登记。
Docker 和 keepalived 直接读取本机资源，无需 --address 或登记。Prometheus、Alertmanager、Grafana、Loki、Tempo、otel-collector 必须登记地址；Collector 的监控、健康和 zPages 端口可以分开登记。
ClickHouse 登记 HTTP(S) 地址。nginx 的 --status-path 默认 /nginx_status，HAProxy 的 --stats-uri 默认 /stats。
客户端配置：Kafka 用 client.properties，MySQL 协议组件用 defaults 文件。
口令不能写在命令行上：用 --password-stdin 从标准输入读，用 --password-file 指向已有的口令文件，或者两样都不给，在终端上输入（不回显）。
TLS：MySQL 默认校验服务端证书；自签证书用 --ca-file 指定 CA，确认网络可信时可用 --tls skip-verify。Redis、Kafka、TiDB、StarRocks、Doris 和 HTTP 组件默认不用 TLS。PostgreSQL 默认 prefer，先试 TLS，失败时回退明文。
连接文件：%s。Edge 每次执行技能工具都重新读取，不用重启。
`, strings.Join(skilltool.Components, "、"), file)
	if len(args) == 0 || slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		fmt.Fprint(stdout, usage)
		return 0
	}

	subcommand, args := args[0], args[1:]
	switch subcommand {
	case "add", "test", "list", "remove":
		if os.Geteuid() != 0 {
			fmt.Fprintf(stderr, "picus-edge connections %s 需要 root：连接文件属主是 root、权限 600。请用 sudo 运行。\n", subcommand)
			return 1
		}
		if file != "" && !filepath.IsAbs(file) {
			cwd, err := os.Getwd()
			if err != nil {
				fmt.Fprintln(stderr, "无法找到连接文件。请指定绝对路径。")
				return 1
			}
			file = cwd + string(filepath.Separator) + file
		}
	}
	code := 2
	switch subcommand {
	case "add":
		code = connectionsAdd(args, file, stdin, stdout, stderr)
	case "test":
		code = connectionsTest(args, file, stdout, stderr)
	case "list":
		code = connectionsList(args, file, stdout, stderr)
	case "remove":
		code = connectionsRemove(args, file, stdout, stderr)
	}
	if code == 2 {
		fmt.Fprint(stderr, usage)
	}
	return code
}

func connectionsAdd(args []string, file string, stdin *os.File, stdout, stderr io.Writer) int {
	var conn connection
	var nameFirst bool
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		nameFirst = true
		conn.Name, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.StringVar(&conn.Component, "component", "", "")
	fs.StringVar(&conn.Address, "address", "", "")
	fs.StringVar(&conn.Username, "user", "", "")
	passwordStdin := fs.Bool("password-stdin", false, "")
	fs.StringVar(&conn.PasswordFile, "password-file", "", "")
	fs.StringVar(&conn.Database, "database", "", "")
	fs.StringVar(&conn.StatusPath, "status-path", "", "")
	fs.StringVar(&conn.StatsURI, "stats-uri", "", "")
	fs.StringVar(&conn.ContextPath, "context-path", "", "")
	fs.StringVar(&conn.ClientConfig, "client-config", "", "")
	fs.StringVar(&conn.TLS, "tls", "", "")
	fs.StringVar(&conn.CAFile, "ca-file", "", "")
	fs.BoolVar(&conn.Scripts, "scripts", false, "")
	// Flag diagnostics can echo an argument value, so only print our own usage.
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	fs.SetOutput(stderr)
	if err != nil {
		fmt.Fprintln(fs.Output(), "参数无效，请按用法填写。")
		return 2
	}
	if nameFirst {
		if fs.NArg() != 0 {
			return 2
		}
	} else {
		if fs.NArg() != 1 {
			return 2
		}
		conn.Name = fs.Arg(0)
	}
	if !skillConnName.MatchString(conn.Name) {
		fmt.Fprintln(stderr, connectionNameError)
		return 2
	}
	var passwordStdinSet, passwordFileSet, clientConfigSet, tlsSet, caFileSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "password-stdin":
			passwordStdinSet = true
		case "password-file":
			passwordFileSet = true
		case "client-config":
			clientConfigSet = true
		case "tls":
			tlsSet = true
		case "ca-file":
			caFileSet = true
		}
	})
	info, registered := skilltool.LookupComponent(conn.Component)
	_, _, validStatusEndpoint := skilltool.StatusEndpoint(conn.Component, conn.StatusPath, conn.StatsURI)
	_, validContextPath := skilltool.HTTPContextPath(conn.Component, conn.ContextPath)
	var invalid string
	switch {
	case !skillConnComponent.MatchString(conn.Component):
		invalid = "--component 必填：以小写字母开头，只能用小写字母、数字、_ 和 -，最长 32 个字符。"
	case info.Local:
		invalid = conn.Component + " 只读取本机资源，无需登记连接。"
	case !validSkillAddress(conn.Address):
		invalid = "--address 必填，请填写有效的 host:port。"
	case !skillConnUser.MatchString(conn.Username):
		invalid = "--user 只能用可见的 ASCII 字符，最长 128 个字符。"
	case !validContextPath:
		invalid = "--context-path 只支持 Nacos、Eureka 和 DolphinScheduler 的 Web 路径前缀。"
	case !validStatusEndpoint:
		invalid = "--status-path 只支持 nginx 状态路径，--stats-uri 只支持 HAProxy stats URI（查询串只能是 ?stats）。"
	case conn.Component == skilltool.ProtocolOracle && !validSkillDatabase(conn.Component, conn.Database):
		invalid = "Oracle 连接需要 --database 服务名，可用字母、数字、点、连字符和下划线，最长 128 个字符。"
	case !validSkillDatabase(conn.Component, conn.Database):
		invalid = "--database 只能用字母、数字和 _，最长 64 个字符。"
	case passwordStdinSet && passwordFileSet:
		invalid = "--password-stdin 和 --password-file 只能用一个。"
	case clientConfigSet && registered && info.ClientConfig == "":
		invalid = conn.Component + " 不支持 --client-config。需要口令时用 --password-stdin 或 --password-file。"
	case tlsSet && conn.TLS != skillTLSVerify && conn.TLS != skillTLSSkipVerify && conn.TLS != skillTLSDisable:
		invalid = "--tls 只能是 verify、skip-verify 或 disable。"
	case (tlsSet || caFileSet) && !info.TLS:
		invalid = conn.Component + " 不支持 --tls 和 --ca-file。"
	case caFileSet && (conn.TLS == skillTLSSkipVerify || conn.TLS == skillTLSDisable):
		invalid = "--ca-file 用来校验证书，不能和 --tls skip-verify 或 disable 一起用。"
	case clientConfigSet && info.ClientConfig != "" && (tlsSet || caFileSet):
		invalid = "用 --client-config 时，请在客户端配置文件中设置 TLS。"
	}
	if invalid != "" {
		fmt.Fprintln(stderr, invalid)
		return 2
	}

	if conn.Component == "proxysql" {
		fmt.Fprintln(stderr, "ProxySQL 管理端口请使用 admin-stats_credentials 中的只读账号。")
	}
	if !registered {
		fmt.Fprintf(stderr, "组件 %s 不是内置组件（%s）：只有技能自带的脚本工具会用到这条连接，connections test 不测它。\n",
			conn.Component, strings.Join(skilltool.Components, "、"))
	}
	for _, option := range []struct {
		label string
		path  string
		set   bool
	}{
		{"口令文件", conn.PasswordFile, passwordFileSet},
		{"客户端配置", conn.ClientConfig, clientConfigSet},
		{"CA 文件", conn.CAFile, caFileSet},
	} {
		if !option.set {
			continue
		}
		var reason error
		if option.path == "" || !validSkillFilePath(option.path) {
			reason = errors.New("请填写有效的绝对路径")
		} else {
			f, err := protectedSkillFile(option.path)
			if err != nil {
				reason = err
			} else {
				f.Close()
			}
		}
		if reason != nil {
			displayPath := option.path
			if strings.ContainsAny(displayPath, "\x00\r\n") {
				displayPath = fmt.Sprintf("%q", displayPath)
			}
			fmt.Fprintf(stderr, "%s %s 不满足要求：%v。要属于 root、权限 600，所在目录不能被别人写。\n",
				option.label, displayPath, reason)
			return 1
		}
	}

	unlock, err := lockConnections(file, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "锁不了连接文件所在的目录：%v\n", err)
		return 1
	}
	defer unlock()
	all, err := loadConnections(file)
	if err != nil {
		fmt.Fprintf(stderr, "现有的连接文件读不了：%v。先修好（属主 root、chmod 600）或移走它，再执行。\n", err)
		return 1
	}
	index := slices.IndexFunc(all, func(c connection) bool { return c.Name == conn.Name })
	var old connection
	if index >= 0 {
		old = all[index]
	}

	var input []byte
	switch {
	case *passwordStdin:
		input, err = io.ReadAll(io.LimitReader(stdin, skillPasswordLimit+3))
	case !passwordFileSet && stdin != nil && term.IsTerminal(int(stdin.Fd())):
		if index < 0 {
			fmt.Fprintf(stderr, "%s 的口令（不回显，直接回车表示不设口令）：", conn.Name)
		} else {
			fmt.Fprintf(stderr, "%s 的口令（不回显，直接回车沿用原来的口令）：", conn.Name)
		}
		input, err = term.ReadPassword(int(stdin.Fd()))
		fmt.Fprintln(stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, "读不到口令。请检查标准输入后重试。")
		return 2
	}
	password := string(input)
	if *passwordStdin {
		password = strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r")
	}
	if *passwordStdin && password == "" {
		fmt.Fprintln(stderr, "--password-stdin 需要非空口令。")
		return 2
	}
	if len(password) > skillPasswordLimit || strings.ContainsAny(password, "\r\n\x00") {
		fmt.Fprintln(stderr, "口令最多 1024 字节，不能含回车、换行或空字节。")
		return 2
	}
	secret := managedSecret(file, conn.Name)
	if password != "" {
		conn.PasswordFile = secret
	} else if !passwordFileSet {
		conn.PasswordFile = old.PasswordFile
	}
	if index >= 0 {
		all[index] = conn
	} else {
		all = append(all, conn)
	}
	if err := checkConnections(file, all); err != nil {
		fmt.Fprintf(stderr, "连接配置无效：%v\n", err)
		return 1
	}
	var staged string
	if password != "" {
		staged, err = stageSkillSecret(file, conn.Name, password)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer os.Remove(staged)
	}
	if err := writeConnections(file, all); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if staged != "" {
		if err := commitSkillSecret(staged, file, conn.Name); err != nil {
			fmt.Fprintf(stderr, "连接文件已更新，但口令文件没能改名到位：%v。请重新执行这条 add。\n", err)
			return 1
		}
	}
	if _, err := loadConnections(file); err != nil {
		fmt.Fprintf(stderr, "已写入，但 Edge 读不了这个文件：%v\n", err)
		return 1
	}
	if old.PasswordFile == secret && conn.PasswordFile != secret {
		if err := protectedSkillDirs(secret, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "连接已更新，但旧口令文件的目录不满足要求：%v\n", err)
			return 1
		}
		if err := os.Remove(secret); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "连接已更新，但旧口令文件删不掉：%v\n", err)
			return 1
		}
	}
	if index < 0 {
		fmt.Fprintf(stdout, "已登记连接 %s（%s %s）。\n", conn.Name, conn.Component, conn.Address)
	} else {
		fmt.Fprintf(stderr, "连接 %s 已存在，已覆盖：%s %s → %s %s。\n", conn.Name, old.Component, old.Address, conn.Component, conn.Address)
		fmt.Fprintf(stdout, "已更新连接 %s（%s %s）。\n", conn.Name, conn.Component, conn.Address)
	}
	fmt.Fprintf(stdout, "下一步：picus-edge connections test %s。Edge 每次执行技能工具都重新读取连接文件，不用重启。\n", conn.Name)
	return 0
}

func connectionsList(args []string, file string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	fs.SetOutput(stderr)
	if err != nil || fs.NArg() != 0 {
		return 2
	}
	all, err := loadConnections(file)
	if err != nil {
		fmt.Fprintf(stderr, "连接文件读不了：%v\n", err)
		return 1
	}
	if len(all) == 0 {
		fmt.Fprintln(stdout, "还没有登记连接。用 picus-edge connections add 登记。")
		return 0
	}

	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "名字\t组件\t地址\t用户\t口令\tTLS")
	for _, conn := range all {
		user := conn.Username
		if user == "" {
			user = "-"
		}
		secret := "无"
		if conn.PasswordFile != "" || conn.ClientConfig != "" {
			secret = "已设置"
		}
		tls := conn.TLS
		if tls == "" {
			tls = "默认"
		}
		if conn.CAFile != "" {
			tls += "+CA"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", conn.Name, conn.Component, conn.Address, user, secret, tls)
	}
	table.Flush()
	return 0
}

func connectionsRemove(args []string, file string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	fs.SetOutput(stderr)
	if err != nil || fs.NArg() != 1 {
		return 2
	}
	name := fs.Arg(0)
	if !skillConnName.MatchString(name) {
		fmt.Fprintln(stderr, connectionNameError)
		return 2
	}
	unlock, err := lockConnections(file, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "锁不了连接文件所在的目录：%v\n", err)
		return 1
	}
	defer unlock()
	all, err := loadConnections(file)
	if err != nil {
		fmt.Fprintf(stderr, "连接文件读不了：%v\n", err)
		return 1
	}
	index := slices.IndexFunc(all, func(c connection) bool { return c.Name == name })
	if index < 0 {
		fmt.Fprintf(stderr, "没有名为 %s 的连接。\n", name)
		return 1
	}
	old := all[index]
	if err := writeConnections(file, slices.Delete(all, index, index+1)); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if secret := managedSecret(file, name); old.PasswordFile == secret {
		if err := protectedSkillDirs(secret, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "连接已删除，但口令文件的目录不满足要求：%v\n", err)
			return 1
		}
		if err := os.Remove(secret); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "连接已删除，但口令文件删不掉：%v\n", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "已删除连接 %s。\n", name)
	return 0
}

func connectionsTest(args []string, file string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	component := fs.String("component", "", "")
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	fs.SetOutput(stderr)
	if err != nil || fs.NArg() > 1 {
		return 2
	}
	if *component != "" {
		driver, info, ok := skillclient.DriverFor(*component)
		if !ok || !info.Local || fs.NArg() != 0 {
			return 2
		}
		passed, detail := testConnection(context.Background(), &skillToolRunner{}, driver, connection{Component: info.Name, Address: info.DefaultAddress})
		fmt.Fprintf(stdout, "%s：%s\n", info.Name, detail)
		if !passed {
			return 1
		}
		return 0
	}
	name := fs.Arg(0)
	if fs.NArg() == 1 && !skillConnName.MatchString(name) {
		fmt.Fprintln(stderr, connectionNameError)
		return 2
	}
	all, err := loadConnections(file)
	if err != nil {
		fmt.Fprintf(stderr, "连接文件读不了：%v\n", err)
		return 1
	}
	if name != "" {
		index := slices.IndexFunc(all, func(c connection) bool { return c.Name == name })
		if index < 0 {
			fmt.Fprintf(stderr, "没有名为 %s 的连接。\n", name)
			return 1
		}
		all = all[index : index+1]
	}
	if len(all) == 0 {
		fmt.Fprintln(stdout, "还没有登记连接。有本机默认端口的组件可以直接连接。Docker 和 keepalived 直接读取本机资源。")
		return 0
	}

	r := &skillToolRunner{}
	ctx := context.Background()
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	var passed, failed, skipped int
	for _, conn := range all {
		status := "跳过"
		detail := "没有内置的连通测试，只有技能自带的脚本工具会用这条连接"
		if driver, _, ok := skillclient.DriverFor(conn.Component); !ok {
			skipped++
		} else if ok, message := testConnection(ctx, r, driver, conn); ok {
			status, detail = "通过", message
			passed++
		} else {
			status, detail = "失败", message
			failed++
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", status, conn.Name, conn.Component, conn.Address, detail)
	}
	table.Flush()
	fmt.Fprintf(stdout, "%d 条通过，%d 条失败，%d 条跳过。\n", passed, failed, skipped)
	if failed > 0 {
		return 1
	}
	return 0
}

// writeConnections replaces file with all atomically: a temporary file in the same directory, mode
// 0600, owner root, synced, renamed over file, then the directory synced.
func writeConnections(file string, all []connection) error {
	if all == nil {
		all = []connection{}
	}
	data, err := yaml.Marshal(struct {
		Connections []connection `yaml:"connections"`
	}{all})
	if err != nil {
		return errors.New("无法生成连接文件的 YAML")
	}
	const header = "# picus-edge 的组件连接，由 picus-edge connections 维护，也可以手工编辑，格式见 docs/部署.md。\n" +
		"# 口令不写在这里：password_file 指向只含口令的文件。命令重写这个文件时不保留注释。\n"
	if len(header)+len(data) > skillConnMaxBytes {
		return errors.New("连接文件超过 64 KiB，请缩短配置")
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建不了连接文件的目录：%w", err)
	}
	f, err := os.CreateTemp(dir, ".connections-*.tmp")
	if err != nil {
		return fmt.Errorf("建不了临时连接文件：%w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("设不了连接文件的权限：%w", err)
	}
	if _, err := f.Write(append([]byte(header), data...)); err != nil {
		return fmt.Errorf("写不了连接文件：%w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("同步不了连接文件：%w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关不了临时连接文件：%w", err)
	}
	if err := os.Chown(tmp, 0, 0); err != nil {
		return fmt.Errorf("设不了连接文件的属主：%w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("打不开连接文件的目录：%w", err)
	}
	defer d.Close()
	if err := os.Rename(tmp, file); err != nil {
		return fmt.Errorf("替换不了连接文件：%w", err)
	}
	if err := d.Sync(); err != nil {
		return fmt.Errorf("已替换连接文件，但同步不了目录：%w", err)
	}
	return nil
}

// managedSecret is the password file connections add writes for name: <dir of file>/secrets/<name>.
func managedSecret(file, name string) string {
	return filepath.Join(filepath.Dir(file), "secrets", name)
}

// stageSkillSecret writes password to a new temporary file beside managedSecret(file, name), in a
// 0700 directory, mode 0600, owner root, synced; it returns that file's path. Nothing reads it yet.
func stageSkillSecret(file, name, password string) (string, error) {
	target := managedSecret(file, name)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return "", fmt.Errorf("建不了连接文件的目录：%w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("建不了口令目录：%w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("检查不了口令目录：%w", err)
	}
	if !info.IsDir() || skillFileUID(info) != 0 {
		return "", errors.New("口令目录必须是 root 拥有的真实目录")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("设不了口令目录的权限：%w", err)
	}
	if err := protectedSkillDirs(target, 0); err != nil {
		return "", fmt.Errorf("口令目录不满足要求：%w", err)
	}
	f, err := os.CreateTemp(dir, "."+name+"-*.tmp")
	if err != nil {
		return "", fmt.Errorf("建不了临时口令文件：%w", err)
	}
	tmp := f.Name()
	staged := false
	defer func() {
		f.Close()
		if !staged {
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return "", fmt.Errorf("设不了口令文件的权限：%w", err)
	}
	if err := f.Chown(0, 0); err != nil {
		return "", fmt.Errorf("设不了口令文件的属主：%w", err)
	}
	if _, err := f.WriteString(password); err != nil {
		return "", fmt.Errorf("写不了口令文件：%w", err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("同步不了口令文件：%w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("关不了临时口令文件：%w", err)
	}
	staged = true
	return tmp, nil
}

// commitSkillSecret renames the staged file over managedSecret(file, name) and syncs the directory.
func commitSkillSecret(staged, file, name string) error {
	target := managedSecret(file, name)
	d, err := os.Open(filepath.Dir(target))
	if err != nil {
		return fmt.Errorf("打不开口令目录：%w", err)
	}
	defer d.Close()
	if err := os.Rename(staged, target); err != nil {
		return fmt.Errorf("替换不了口令文件：%w", err)
	}
	if err := d.Sync(); err != nil {
		return fmt.Errorf("同步不了口令目录：%w", err)
	}
	return nil
}

// testConnection uses the same protected target and native driver as a skill tool.
func testConnection(ctx context.Context, r *skillToolRunner, driver skillclient.Driver, conn connection) (bool, string) {
	const timeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()
	registered := &conn
	if info, _ := skilltool.LookupComponent(conn.Component); info.Local {
		registered = nil
	}
	target, err := r.nativeTarget(registered, conn.Component, conn.Address, timeout)
	if err != nil {
		return false, "连接配置读不了：" + err.Error()
	}
	var detail string
	err = r.callNative(target, func() error {
		var err error
		detail, err = driver.Probe(ctx, target)
		return err
	})
	if ctx.Err() != nil {
		return false, fmt.Sprintf("超时（10 秒），地址 %s 可能不通", conn.Address)
	}
	if err == nil {
		key := conn.versionKey()
		r.versions.put(key, skillVersion{Detected: target.ProbedVersion(), at: time.Now()})
		return true, fmt.Sprintf("%s（%d ms）", target.Sanitize(detail), time.Since(started).Milliseconds())
	}
	var classified *skillclient.Error
	if !errors.As(err, &classified) {
		classified = skillclient.Errorf(skillclient.KindProtocol, "native client failed")
	}
	detail = target.Sanitize(classified.Msg)
	switch classified.Kind {
	case skillclient.KindAuth:
		detail = "口令或账号不对：" + detail
	case skillclient.KindTLS:
		detail += "。TLS 没通过：服务端用自签证书时用 --ca-file 指定签发它的 CA，确认网络可信后也可以用 --tls skip-verify；服务端没开 TLS 时用 --tls disable（重新执行 connections add 这条连接）"
	case skillclient.KindConnect:
		detail = fmt.Sprintf("连接 %s 异常：%s", conn.Address, detail)
	case skillclient.KindTimeout:
		detail = fmt.Sprintf("超时（10 秒），地址 %s 可能不通", conn.Address)
	case skillclient.KindConfig:
		detail = "连接配置不支持：" + detail
	case skillclient.KindServer:
		detail = "组件返回错误：" + detail
	}
	return false, detail
}
