package edge

import (
	"context"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/shirou/gopsutil/v4/process"
)

func listProcesses(ctx context.Context, out io.Writer) int {
	processes, err := process.ProcessesWithContext(ctx)
	if err != nil {
		fmt.Fprintf(out, "cannot list processes: %v\n", err)
		return 1
	}
	if len(processes) == 0 {
		fmt.Fprintln(out, "cannot list processes: no processes available")
		return 1
	}
	type row struct {
		pid                              int32
		user, cpu, mem, elapsed, command string
		cpuValue                         float64
	}
	rows := make([]row, 0, len(processes))
	now := time.Now()
	for _, p := range processes {
		if ctx.Err() != nil {
			return -1
		}
		r := row{pid: p.Pid, user: "?", cpu: "-", mem: "-", elapsed: "-", command: "?", cpuValue: -1}
		if user, err := p.UsernameWithContext(ctx); err == nil && user != "" {
			r.user = strings.Map(func(c rune) rune {
				if unicode.IsControl(c) {
					return -1
				}
				return c
			}, user)
		}
		if cpu, err := p.CPUPercentWithContext(ctx); err == nil && cpu >= 0 && !math.IsNaN(cpu) && !math.IsInf(cpu, 0) {
			r.cpuValue, r.cpu = cpu, fmt.Sprintf("%.1f", cpu)
		}
		if mem, err := p.MemoryPercentWithContext(ctx); err == nil && mem >= 0 && !math.IsNaN(float64(mem)) && !math.IsInf(float64(mem), 0) {
			r.mem = fmt.Sprintf("%.1f", mem)
		}
		if created, err := p.CreateTimeWithContext(ctx); err == nil && created > 0 && created <= now.UnixMilli() {
			r.elapsed = processElapsed(now.Sub(time.UnixMilli(created)))
		}
		if name, err := p.NameWithContext(ctx); err == nil {
			r.command = processName(name)
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].cpuValue == rows[j].cpuValue {
			return rows[i].pid < rows[j].pid
		}
		return rows[i].cpuValue > rows[j].cpuValue
	})
	table := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
	defer table.Flush()
	fmt.Fprintln(table, "PID\tUSER\t%CPU\t%MEM\tELAPSED\tCOMMAND")
	for _, r := range rows[:min(len(rows), 200)] {
		if ctx.Err() != nil {
			return -1
		}
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%s\n", r.pid, r.user, r.cpu, r.mem, r.elapsed, r.command)
	}
	return 0
}

// processName keeps only the first name token and never asks for the command line.
func processName(name string) string {
	if i := strings.IndexFunc(name, unicode.IsSpace); i >= 0 {
		name = name[:i]
	}
	name = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return -1
		}
		return c
	}, name)
	if len(name) > 64 {
		name = strings.ToValidUTF8(name[:64], "")
	}
	return name
}

func processElapsed(elapsed time.Duration) string {
	if days := elapsed / (24 * time.Hour); days > 0 {
		return fmt.Sprintf("%dd%02dh", days, elapsed/time.Hour%24)
	}
	return fmt.Sprintf("%02d:%02d:%02d", elapsed/time.Hour, elapsed/time.Minute%60, elapsed/time.Second%60)
}
