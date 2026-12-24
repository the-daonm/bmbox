package cmd

import (
	"context"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/the-daonm/bmbox/pkg/node"
)

var nodeAgentCmd = &cobra.Command{
	Use:    "node-agent CONFIG",
	Short:  "Run one node: its BMC and its QEMU (started by up in the node's container)",
	Hidden: true,
	Args:   cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := node.LoadConfig(args[0])
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return node.Run(ctx, c)
	},
}

func init() { rootCmd.AddCommand(nodeAgentCmd) }
