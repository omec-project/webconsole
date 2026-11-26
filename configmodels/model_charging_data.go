// SPDX-FileCopyrightText: 2026 Forsway Scandinavia AB
// SPDX-License-Identifier: Apache-2.0

package configmodels

// ChargingDataInfo is the charging of an application filtering rule's traffic, served to the
// PCF as the PCC rule's charging data (TS 29.512 ChargingData).
type ChargingDataInfo struct {
	// rating group the rule's usage is charged under; required, and not 0, which reads as unset
	RatingGroup int32 `json:"rating-group,omitempty"`

	// service identifier; 0 is none
	ServiceId int32 `json:"service-id,omitempty"`

	// whether online charging applies; unset leaves the PDU session's default charging method
	Online *bool `json:"online,omitempty"`

	// whether offline charging applies; unset leaves the PDU session's default charging method
	Offline *bool `json:"offline,omitempty"`

	// DURATION, VOLUME, DURATION_VOLUME or EVENT; unset is none
	MeteringMethod string `json:"metering-method,omitempty"`
}
