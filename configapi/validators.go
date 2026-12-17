// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2025 Canonical Ltd

package configapi

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	NAME_PATTERN = "^[a-zA-Z][a-zA-Z0-9-_]{1,255}$"
	FQDN_PATTERN = "^([a-zA-Z0-9][a-zA-Z0-9-]+\\.){2,}([a-zA-Z]{2,6})$"
)

func isValidName(name string) bool {
	nameMatch, err := regexp.MatchString(NAME_PATTERN, name)
	if err != nil {
		return false
	}
	return nameMatch
}

func isValidFQDN(fqdn string) bool {
	fqdnMatch, err := regexp.MatchString(FQDN_PATTERN, fqdn)
	if err != nil {
		return false
	}
	return fqdnMatch
}

// maxDnnEncodedOctets is the longest a DNN Network Identifier may be once encoded as labels, each
// one a length octet followed by its characters (TS 23.003 clauses 9.1 and 9.1.1).
const maxDnnEncodedOctets = 63

// dnnLabel is one label of a DNN: ASCII letters, digits and hyphens, beginning and ending with a
// letter or a digit (TS 23.003 clause 9.1, following RFC 1035 and RFC 1123).
var dnnLabel = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$`)

// isValidDnn reports whether dnn is a DNN Network Identifier as TS 23.003 clause 9.1.1 defines it
// (clause 9A applies the APN rules to DNNs): one or more dot-separated labels, at most 63 octets
// once encoded, not starting with "rac", "lac", "sgsn" or "rnc" and not ending in ".gprs". The case
// of a letter is not significant (clause 9.1), so neither is it in those two checks. A device
// group's DNN is the one UEs request and the SMF serves, so a full DNN carrying an Operator
// Identifier (which ends in ".gprs", clause 9.1.2) is not one.
func isValidDnn(dnn string) bool {
	labels := strings.Split(dnn, ".")
	// Each label is encoded as one length octet followed by its characters, with no dots and no
	// terminating zero octet (clause 9.1). The text already holds one dot between each pair of
	// labels, so this is len(dnn)+1: a 62-character DNN is the longest whatever its labels.
	encodedOctets := 0
	for _, label := range labels {
		if !dnnLabel.MatchString(label) {
			return false
		}
		encodedOctets += 1 + len(label)
	}
	if encodedOctets > maxDnnEncodedOctets {
		return false
	}
	lower := strings.ToLower(dnn)
	for _, prefix := range []string{"rac", "lac", "sgsn", "rnc"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return !strings.EqualFold(labels[len(labels)-1], "gprs")
}

func isValidUpfPort(port string) bool {
	portNum, err := strconv.Atoi(port)
	if err != nil {
		return false
	}
	return portNum >= 0 && portNum <= 65535
}

func isValidGnbTac(tac int32) bool {
	return tac >= 1 && tac <= 16777215
}

// The first digits of an IMSI are its home PLMN (MCC+MNC), so a subscriber whose IMSI does not
// start with a slice's PLMN does not belong to that network and its records would be filed under
// the wrong serving PLMN — an empty PLMN means the slice hasn't been assigned one yet and is not
// something this check can validate against. A PLMN with only one of MCC/MNC set is neither
// unassigned nor complete, so it is rejected rather than treated as a usable prefix.
func isValidImsiForPlmn(imsi, mcc, mnc string) bool {
	if mcc == "" && mnc == "" {
		return true
	}
	if mcc == "" || mnc == "" {
		return false
	}
	return strings.HasPrefix(imsi, mcc+mnc)
}

// A PLMN is either fully unassigned (both MCC and MNC empty) or fully specified -- one set
// without the other cannot identify a home network and must not be stored, since a slice's PLMN
// is treated as immutable once non-zero and the operator would then have no way to complete it
// short of deleting and recreating the slice.
func isCompletePlmn(mcc, mnc string) bool {
	return (mcc == "") == (mnc == "")
}

// A rate is normalised to bps and stored in a signed 32-bit field, so a negative rate is not a
// rate at all and one that does not fit the field cannot be served as configured.
func isValidBitrate(value int32, unit string) bool {
	if value < 0 {
		return false
	}
	multiplier, _ := bitrateMultiplier(unit)
	return int64(value)*multiplier <= math.MaxInt32
}

// A device group rate is normalised to bps and stored in a signed 64-bit field. A negative rate is
// not a rate, and one above what the served string can express cannot be served as configured, so
// the group is refused rather than accepted carrying a rate the operator never asked for.
//
// The bound is checked by dividing rather than multiplying because the product is what overflows:
// the field is wide enough that a Gbps rate can wrap it, and a wrapped product lands back inside
// any range a multiplication would be compared against.
func isValidDeviceGroupBitrate(value int64, unit string) bool {
	if value < 0 {
		return false
	}
	multiplier, _ := bitrateMultiplier(unit)
	return value <= maxDeviceGroupBitrateBps/multiplier
}

// nonGbr5QiPriorityLevel holds the standardized Non-GBR 5QIs of TS 23.501 Table 5.7.4-1 and the
// default priority level each one carries. The subscribed default 5QI shall be one of these
// (TS 23.501 clause 5.7.2.7), so it is both the set a device group's QoS is validated against and
// the order a default is chosen in: the 5QI number is no measure of priority (5QI 69 is priority 5,
// 5QI 5 is priority 10), and a lower level is the more important flow.
var nonGbr5QiPriorityLevel = map[int32]int32{
	5:  10,
	6:  60,
	7:  70,
	8:  80,
	9:  90,
	10: 90,
	69: 5,
	70: 55,
	79: 65,
	80: 68,
}

func isNonGbr5Qi(qci int32) bool {
	_, ok := nonGbr5QiPriorityLevel[qci]
	return ok
}
