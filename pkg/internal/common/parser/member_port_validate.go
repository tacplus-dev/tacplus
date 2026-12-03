// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"fmt"
	"sort"
)

// ValidateMemberPort enforces the (spec.member_port) contract at generation
// time (tacplus#212). A service declares one black-box member transport: the
// member port (server TLS plus framed kernel tokens) or the deprecated
// mTLS-era (spec.smb), never both, since two transports for the same member
// traffic would leave which one guards it to the deployment.
func ValidateMemberPort(dp *DescriptorParser) error {
	if dp == nil {
		return nil
	}
	var both []string
	for _, fd := range dp.GetAllFiles() {
		for si := range fd.Services {
			svc := &fd.Services[si]
			if svc.IsMemberPort && svc.IsSMB {
				both = append(both, fd.Package+"."+svc.Name)
			}
		}
	}
	if len(both) == 0 {
		return nil
	}
	sort.Strings(both)
	return fmt.Errorf(
		"member port error: %s declares both (spec.member_port) and the deprecated (spec.smb); "+
			"member traffic goes through the member port only: remove (spec.smb)",
		both[0])
}

// MemberPortOwnCertLabel is the one service that may declare
// (spec.member_port) without auto_tls: kernel, the certificate authority,
// which issues the certificates auto_tls delivers and so has none from it. It
// supplies its own serving certificate to the member port it constructs, and
// its ServiceManager owns no member port. Server TLS and the member token
// checks are unchanged (Jody, 2026-12-02, tacplus#1222).
const MemberPortOwnCertLabel = WellKnownStateHostLabel

// ValidateMemberPortServingCert enforces that a (spec.member_port) service has
// a serving certificate to serve: auto_tls's, or, for kernel alone, its own. A
// member port never falls back to plaintext, so every other service without
// auto_tls fails generation.
func ValidateMemberPortServingCert(serviceLabel string, hasAutoTls bool) error {
	if hasAutoTls || serviceLabel == MemberPortOwnCertLabel {
		return nil
	}
	return fmt.Errorf(
		"%q declares (spec.member_port), which serves TLS with the member's serving certificate: "+
			"declare auto_tls on its (spec.service_state) (only %s, the certificate authority, supplies its own)",
		serviceLabel, MemberPortOwnCertLabel)
}
