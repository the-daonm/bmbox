package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/the-daonm/bmbox/pkg/engine"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

var powerCmd = &cobra.Command{
	Use:   "power",
	Short: "Control a node's power without its BMC (runtime: container)",
	Long: `power turns a node on or off from this host. It needs no BMC and no password,
but root, and a lab with runtime: container.

off and cycle cut the power, as a BMC does: the operating system does not shut
down first.`,
	// Without these, a misspelt action prints the help and succeeds.
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
}

func init() {
	for _, a := range []struct{ name, short string }{
		{"on", "Power a node on"},
		{"off", "Cut a node's power"},
		{"cycle", "Cut a node's power and turn it on again"},
		{"status", "Print whether a node is running or shutoff"},
	} {
		c := &cobra.Command{
			Use:               a.name + " NODE",
			Short:             a.short,
			Args:              cobra.ExactArgs(1),
			ValidArgsFunction: completeNodes,
			RunE: func(cmd *cobra.Command, args []string) error {
				lab, _, err := resolveLab()
				if err != nil {
					return err
				}
				ws, err := workspace.Open()
				if err != nil {
					return err
				}
				state, err := engine.Power(cmd.Context(), lab, args[0], a.name, ws)
				if err != nil {
					return err
				}
				if a.name == "status" {
					fmt.Println(state)
				} else {
					fmt.Fprintf(progress(), "%s: %s\n", args[0], state)
				}
				return nil
			},
		}
		addLabFlag(c)
		powerCmd.AddCommand(c)
	}
	rootCmd.AddCommand(powerCmd)
}
