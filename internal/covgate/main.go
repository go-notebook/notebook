// Command covgate is the 100% coverage gate of the CI: it reads a Go coverage
// profile (go test -coverprofile) and fails when any statement is not covered,
// naming each uncovered block.
//
// `go tool cover -func` prints a total rounded to one decimal, so a gate that
// compares that number lets a few missed statements through (one in 4000 is
// 99.975%, printed 100.0%) and, worse, lets a statement that runs only when
// the scheduler is kind pass on one run and fail on another. covgate counts
// statements, prints the exact figure, and lists what is missed, so a red run
// says where.
//
//	covgate cover.out
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// osExit is os.Exit, replaced by tests.
var osExit = os.Exit

func main() {
	root := RootCmd()
	root.SetOut(os.Stdout)
	root.SetErr(os.Stderr)
	if err := root.Execute(); err != nil {
		osExit(1)
	}
}

// RootCmd returns the covgate command.
func RootCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "covgate PROFILE",
		Short:         "Fail unless every statement of a Go coverage profile is covered",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := os.Open(args[0])
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "covgate:", err)
				return err
			}
			defer f.Close()
			return gate(f, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

// block is a block of statements of a profile.
type block struct {
	where string // file:line.col,line.col
	stmts int
	count int
}

// gate reads a profile, prints the exact coverage to out and the uncovered
// blocks to errs, and fails when there is one.
func gate(profile io.Reader, out, errs io.Writer) error {
	blocks, err := read(profile)
	if err != nil {
		fmt.Fprintln(errs, "covgate:", err)
		return err
	}
	total, covered := 0, 0
	var missed []block
	for _, b := range blocks {
		total += b.stmts
		if b.count > 0 {
			covered += b.stmts
		} else {
			missed = append(missed, b)
		}
	}
	pct := 100.0
	if total > 0 {
		pct = 100 * float64(covered) / float64(total)
	}
	fmt.Fprintf(out, "coverage: %.3f%% (%d of %d statements)\n", pct, covered, total)
	for _, b := range missed {
		fmt.Fprintf(errs, "uncovered: %s (%d statements)\n", b.where, b.stmts)
	}
	if len(missed) > 0 {
		return fmt.Errorf("%d uncovered blocks, %d statements", len(missed), total-covered)
	}
	return nil
}

// read parses a profile. A block that several test binaries instrument is one
// block, covered when any of them ran it: go test already merges the
// profiles of its packages, and a profile made by hand may repeat a block.
func read(profile io.Reader) ([]block, error) {
	byWhere := map[string]*block{}
	sc := bufio.NewScanner(profile)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	first := true
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if first {
			first = false
			if !strings.HasPrefix(line, "mode: ") {
				return nil, fmt.Errorf("line 1: %q is not a mode line", line)
			}
			continue
		}
		where, rest, ok1 := strings.Cut(line, " ")
		fstmts, fcount, ok2 := strings.Cut(rest, " ")
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("line %d: %q is not a block", n, line)
		}
		stmts, err1 := strconv.Atoi(fstmts)
		count, err2 := strconv.Atoi(fcount)
		if err1 != nil || err2 != nil || stmts < 0 || count < 0 {
			return nil, fmt.Errorf("line %d: %q has a bad count", n, line)
		}
		if b, ok := byWhere[where]; ok {
			b.count += count
			continue
		}
		byWhere[where] = &block{where, stmts, count}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if first {
		return nil, fmt.Errorf("the profile is empty")
	}
	blocks := make([]block, 0, len(byWhere))
	for _, b := range byWhere {
		blocks = append(blocks, *b)
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].where < blocks[j].where })
	return blocks, nil
}
