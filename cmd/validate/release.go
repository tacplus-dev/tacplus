// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package validate

import (
	"crypto/sha256"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/mod/semver"

	"github.com/tacplus-dev/tacplus/pkg/protovalidate"
)

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:   "release PRIOR_TAG PRIOR.pb PRIOR_SHA256 NEXT_TAG NEXT.pb",
		Short: "Check same-major compatibility of complete protobuf descriptor sets",
		Args:  cobra.ExactArgs(5),
		RunE: func(_ *cobra.Command, args []string) error {
			prior, next := args[0], args[3]
			for _, tag := range []string{prior, next} {
				if !semver.IsValid(tag) || semver.Canonical(tag) != tag || semver.Prerelease(tag) != "" {
					return fmt.Errorf("expected vMAJOR.MINOR.PATCH, got %q", tag)
				}
			}
			if semver.Compare(next, prior) <= 0 {
				return fmt.Errorf("candidate must be newer than %s", prior)
			}
			if semver.Major(prior) != semver.Major(next) {
				return fmt.Errorf("major transition requires separate offline approval")
			}
			minor := semver.MajorMinor(prior) != semver.MajorMinor(next)
			if minor && next != semver.MajorMinor(next)+".0" {
				return fmt.Errorf("PATCH requires a baseline on the same minor line")
			}
			baseline, err := os.ReadFile(args[1])
			if err != nil {
				return err
			}
			if fmt.Sprintf("%x", sha256.Sum256(baseline)) != args[2] {
				return fmt.Errorf("baseline SHA-256 mismatch")
			}
			candidate, err := os.ReadFile(args[4])
			if err != nil {
				return err
			}
			return protovalidate.CheckRelease(baseline, candidate, minor)
		},
	})
}
