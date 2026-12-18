// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package validate

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/tacplus-dev/tacplus/pkg/protovalidate"
)

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:   "contracts OUT.pb",
		Short: "Write the descriptor set of the embedded system contracts, the baseline `validate release` compares",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			data, err := protovalidate.SystemContracts()
			if err != nil {
				return err
			}
			return os.WriteFile(args[0], data, 0o644)
		},
	})
}
