package main

import (
	"errors"
	"os"

	"github.com/spf13/cobra"
	"github.com/vugarli/gpuls/internal/verify"
)

func newVerify() *cobra.Command {
	var (
		sent, received string
		dedup          bool
		limit          int
	)
	c := &cobra.Command{
		Use:   "verify",
		Short: "Compare the events a backend stored with the events of a run",
		Long: `Compare the events a backend stored with the events of a run.

Both files are JSON Lines, and only id and seq of each line count. The order
does not matter. The exit code is 0 if the events match, and 1 if not.`,
		Example: "  gpulse verify --sent events.jsonl --received stored.jsonl",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if limit < 0 {
				return errors.New("--limit must not be negative")
			}
			a, err := os.Open(sent)
			if err != nil {
				return err
			}
			defer a.Close()
			b, err := os.Open(received)
			if err != nil {
				return err
			}
			defer b.Close()
			r, err := verify.Compare(verify.Input{Name: sent, Reader: a}, verify.Input{Name: received, Reader: b}, dedup)
			if err != nil {
				return err
			}
			if err := r.WriteText(c.OutOrStdout(), limit); err != nil {
				return runError{err}
			}
			if !r.OK() {
				return runError{errors.New("the received events differ from the sent ones")}
			}
			return nil
		},
	}
	f := c.Flags()
	f.SortFlags = false
	f.StringVar(&sent, "sent", "", "`file` that a file sink wrote during the run (required)")
	f.StringVar(&received, "received", "", "`file` with the events from the backend (required)")
	f.BoolVar(&dedup, "dedup", false, "expect every event once, however often it was sent")
	f.IntVar(&limit, "limit", 100, "most lines to list for each kind of problem, 0 = all")
	for _, name := range []string{"sent", "received"} {
		if err := c.MarkFlagRequired(name); err != nil {
			panic(err)
		}
	}
	return c
}
