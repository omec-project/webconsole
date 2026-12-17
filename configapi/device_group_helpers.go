// SPDX-FileCopyrightText: 2021 Open Networking Foundation <info@opennetworking.org>
// SPDX-FileCopyrightText: 2024 Canonical Ltd
// SPDX-License-Identifier: Apache-2.0

package configapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/omec-project/openapi/v2/models"
	"github.com/omec-project/webconsole/backend/logger"
	"github.com/omec-project/webconsole/configmodels"
	"github.com/omec-project/webconsole/dbadapter"
	"go.mongodb.org/mongo-driver/v2/bson"
)

var rwLock sync.RWMutex

const (
	KBPS = 1000
	MBPS = 1000000
	GBPS = 1000000000

	bitrateUnitBps  = "bps"
	bitrateUnitKbps = "kbps"

	// maxDeviceGroupBitrateBps is the largest device group rate that can be served as configured.
	// ConvertToString names Gbps at most and its numeral has to fit the uint16 every consumer reads
	// it into, so a higher rate is rendered in bps -- which nas's Session-AMBR converter maps to
	// "unit not used" and whose numeral does not parse, leaving the UE with no rate at all. This is
	// deliberately not the MaxInt32 bound the slice rules use: those are per-flow rates in a signed
	// 32-bit field, while these are a session's aggregate in a 64-bit one.
	maxDeviceGroupBitrateBps = maxReadableBitRateNumeral * GBPS
)

func deviceGroupDeleteHelper(groupName string) error {
	logger.ConfigLog.Infof("received Delete Group %s request", groupName)
	if err := updateDeviceGroupInNetworkSlices(groupName); err != nil {
		return fmt.Errorf("error updating device group: %s in network slices: %+v", groupName, err)
	}
	if err := handleDeviceGroupDelete(groupName); err != nil {
		return fmt.Errorf("error deleting device group %s: %+v", groupName, err)
	}
	return nil
}

func updateDeviceGroupInNetworkSlices(groupName string) error {
	filterByDeviceGroup := bson.M{"site-device-group": groupName}
	rawNetworkSlices, err := dbadapter.CommonDBClient.RestfulAPIGetMany(sliceDataColl, filterByDeviceGroup)
	if err != nil {
		logger.DbLog.Errorf("failed to retrieve network slices error: %+v", err)
		return err
	}
	var errorOccurred bool
	for _, rawNetworkSlice := range rawNetworkSlices {
		var networkSlice configmodels.Slice
		if err = json.Unmarshal(configmodels.MapToByte(rawNetworkSlice), &networkSlice); err != nil {
			logger.DbLog.Errorf("could not unmarshal network slice %s", rawNetworkSlice)
			errorOccurred = true
			continue
		}
		prevSlice, err := getSliceByName(networkSlice.SliceName)
		if err != nil || prevSlice == nil {
			logger.ConfigLog.Errorf("failed to look up slice %s while removing device group %s: %+v", networkSlice.SliceName, groupName, err)
			errorOccurred = true
			continue
		}
		networkSlice.SiteDeviceGroup = slices.DeleteFunc(networkSlice.SiteDeviceGroup, func(existingDG string) bool {
			return groupName == existingDG
		})
		if statusCode, err := updateNS(networkSlice, *prevSlice); err != nil {
			logger.ConfigLog.Errorf("Error updating slice: %s status code: %d error: %+v", networkSlice.SliceName, statusCode, err)
			errorOccurred = true
			continue
		}
	}
	if errorOccurred {
		return fmt.Errorf("one or more network slice updates failed (see logs)")
	}
	return nil
}

func deviceGroupPostHelper(requestDeviceGroup configmodels.DeviceGroups, groupName string) (int, error) {
	logger.ConfigLog.Infof("received device group: %s", groupName)

	if err := validateIpDomains(requestDeviceGroup.IpDomainsExpanded, groupName); err != nil {
		return http.StatusBadRequest, err
	}

	for i := range requestDeviceGroup.IpDomainsExpanded {
		ipdomain := &requestDeviceGroup.IpDomainsExpanded[i]
		logger.ConfigLog.Infof("IP Domain details [%d]: %+v", i, ipdomain)
		logger.ConfigLog.Infof("DNN Name : %v", ipdomain.Dnn)
		logger.ConfigLog.Infof("UE Pool  : %v", ipdomain.UeIpPool)
		logger.ConfigLog.Infof("DNS Primary : %v", ipdomain.DnsPrimary)
		logger.ConfigLog.Infof("DNS Secondary : %v", ipdomain.DnsSecondary)
		logger.ConfigLog.Infof("IP MTU : %v", ipdomain.Mtu)
		if ipdomain.UeDnnQos != nil {
			if err := validateUeDnnQos(ipdomain.UeDnnQos, groupName, ipdomain.Dnn); err != nil {
				return http.StatusBadRequest, err
			}
			ipdomain.UeDnnQos.DnnMbrDownlink = convertToBps(ipdomain.UeDnnQos.DnnMbrDownlink, ipdomain.UeDnnQos.BitrateUnit)
			logger.ConfigLog.Infof("MBR DownLink : %v", ipdomain.UeDnnQos.DnnMbrDownlink)
			ipdomain.UeDnnQos.DnnMbrUplink = convertToBps(ipdomain.UeDnnQos.DnnMbrUplink, ipdomain.UeDnnQos.BitrateUnit)
			logger.ConfigLog.Infof("MBR UpLink : %v", ipdomain.UeDnnQos.DnnMbrUplink)

			// Both rates are bps from here on, so the unit has to say so. A GET returns the stored
			// group, and returning the operator's original unit beside a normalised value both
			// contradicts the field description and multiplies the rates again if that document is
			// posted back -- a thousandfold for a group configured in Kbps, with the operator having
			// changed nothing.
			ipdomain.UeDnnQos.BitrateUnit = bitrateUnitBps
		}
	}

	prevDevGroup, err := getDeviceGroupByName(groupName)
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("failed to look up existing device group %s: %w", groupName, err)
	}
	requestDeviceGroup.DeviceGroupName = groupName

	// A device group already tied to a slice inherits that slice's PLMN, so a subscriber whose
	// IMSI belongs to a different home network must not be added to it here either. A device group
	// is not guaranteed to be attached to only one slice, so every associated slice's PLMN must
	// accept the IMSI, not just whichever slice happens to be found first. This is a best-effort
	// pre-check for a fast rejection; syncDeviceGroupSubscriber re-validates under rwLock right
	// before provisioning, since a slice added/removed concurrently with this request could
	// otherwise make this pre-check stale.
	associatedSlices, err := findSlicesByDeviceGroup(groupName)
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("failed to look up slices associated with device group %s: %w", groupName, err)
	}
	for _, slice := range associatedSlices {
		mcc, mnc := slice.SiteInfo.Plmn.Mcc, slice.SiteInfo.Plmn.Mnc
		for _, imsi := range requestDeviceGroup.Imsis {
			if !isValidImsiForPlmn(imsi, mcc, mnc) {
				return http.StatusBadRequest, fmt.Errorf("IMSI %s does not belong to PLMN mcc=%s, mnc=%s of Network Slice %s associated with device group %s", imsi, mcc, mnc, slice.SliceName, groupName)
			}
		}
	}

	if prevDevGroup == nil {
		logger.ConfigLog.Infof("creating new device group %s", groupName)
		statusCode, err := createDG(&requestDeviceGroup)
		if err != nil {
			return statusCode, err
		}
	} else {
		statusCode, err := updateDG(&requestDeviceGroup, prevDevGroup)
		if err != nil {
			return statusCode, err
		}
	}

	return http.StatusOK, nil
}

func createDG(devGroup *configmodels.DeviceGroups) (int, error) {
	if statusCode, err := handleDeviceGroupPost(devGroup, nil); err != nil {
		logger.ConfigLog.Errorf("error creating device group %+v: %+v", devGroup, err)
		return statusCode, err
	}
	return http.StatusOK, nil
}

func updateDG(devGroup *configmodels.DeviceGroups, prevDevGroup *configmodels.DeviceGroups) (int, error) {
	if statusCode, err := handleDeviceGroupPost(devGroup, prevDevGroup); err != nil {
		logger.ConfigLog.Errorf("error updating device group %+v: %+v", devGroup, err)
		return statusCode, err
	}
	return http.StatusOK, nil
}

// A rate that isValidDeviceGroupBitrate rejects is one that cannot be served as configured, so the
// device group is refused rather than accepted with a rate the operator never asked for. Before
// this check the negative rates were clamped to math.MaxInt64, which turned the smallest rate an
// operator can express into the largest one the element can carry.
func validateUeDnnQos(qos *configmodels.DeviceGroupsIpDomainExpandedUeDnnQos, groupName, dnn string) error {
	rates := []struct {
		name  string
		value int64
	}{
		{"dnn-mbr-uplink", qos.DnnMbrUplink},
		{"dnn-mbr-downlink", qos.DnnMbrDownlink},
	}
	for _, rate := range rates {
		if !isValidDeviceGroupBitrate(rate.value, qos.BitrateUnit) {
			return fmt.Errorf("invalid %s %d %q for DNN %s in device group %s", rate.name, rate.value, qos.BitrateUnit, dnn, groupName)
		}
	}
	// The QoS of a device group becomes the subscribed default QoS of its subscribers, whose 5QI
	// shall be a standardized Non-GBR one (TS 23.501 clause 5.7.2.7). A group posted without a
	// traffic class is left to the existing handling of that case.
	if qos.TrafficClass != nil && !isNonGbr5Qi(qos.TrafficClass.Qci) {
		return fmt.Errorf("invalid traffic-class qci %d for DNN %s in device group %s: the subscribed default 5QI must be a standardized Non-GBR 5QI (5, 6, 7, 8, 9, 10, 69, 70, 79 or 80)", qos.TrafficClass.Qci, dnn, groupName)
	}
	return nil
}

// validateIpDomains refuses an ip-domains list whose DNNs cannot be told apart or whose UE IP pools
// cannot be served. Each entry is one DNN of the group: its QoS becomes that DNN's Session-AMBR and
// its pool the one the SMF allocates from for that DNN. Two entries for the same DNN used to be
// accepted, with their rates added into one Session-AMBR and both pools sent for the one DNN, and an
// entry without a DNN, or with one that is no DNN at all, was provisioned under that value. The
// case of a DNN is not significant (TS 23.003 clause 9.1, which clause 9A applies to DNNs), so
// "internet" and "Internet" are the same DNN. A pool is optional here, as before, but one that is
// given must be a prefix, and pools of one group must not overlap: a UE address could then belong to
// either DNN.
func validateIpDomains(ipDomains []configmodels.DeviceGroupsIpDomainExpanded, groupName string) error {
	type uePool struct {
		dnn    string
		pool   string
		prefix netip.Prefix
	}
	dnns := make(map[string]string, len(ipDomains))
	pools := make([]uePool, 0, len(ipDomains))
	for i, ipDomain := range ipDomains {
		dnn := ipDomain.Dnn
		if strings.TrimSpace(dnn) == "" {
			return fmt.Errorf("missing dnn in ip-domains entry %d of device group %s", i, groupName)
		}
		// A DNN that is not one by TS 23.003 clause 9.1.1 is refused rather than corrected: a
		// trimmed "internet " would be stored as something other than what the operator sent, and
		// left as sent it would be a second DNN beside "internet".
		if !isValidDnn(dnn) {
			return fmt.Errorf("invalid dnn %q in device group %s: a DNN is dot-separated labels of letters, digits and hyphens, each beginning and ending with a letter or digit, at most 62 characters, not starting with rac, lac, sgsn or rnc and not ending in .gprs (TS 23.003 clause 9.1.1)", dnn, groupName)
		}
		key := strings.ToLower(dnn)
		if previous, duplicate := dnns[key]; duplicate {
			return fmt.Errorf("DNN %s is configured more than once in device group %s (as %q and %q); configure each DNN once", dnn, groupName, previous, dnn)
		}
		dnns[key] = dnn

		if ipDomain.UeIpPool == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(ipDomain.UeIpPool)
		if err != nil {
			return fmt.Errorf("invalid ue-ip-pool %q for DNN %s in device group %s: must be an IP prefix such as 10.91.0.0/16", ipDomain.UeIpPool, dnn, groupName)
		}
		prefix = prefix.Masked()
		for _, other := range pools {
			if other.prefix.Overlaps(prefix) {
				return fmt.Errorf("ue-ip-pool %s for DNN %s overlaps ue-ip-pool %s for DNN %s in device group %s", ipDomain.UeIpPool, dnn, other.pool, other.dnn, groupName)
			}
		}
		pools = append(pools, uePool{dnn: dnn, pool: ipDomain.UeIpPool, prefix: prefix})
	}
	return nil
}

func convertToBps(val int64, unit string) int64 {
	multiplier, known := bitrateMultiplier(unit)
	if !known {
		logger.ConfigLog.Warnf("unknown bitrate unit: %s, defaulting to bps", unit)
	}
	return val * multiplier
}

// bitrateMultiplier is the bps factor for a unit, and whether the unit was recognised. It is
// separate from convertToBps so that validation, which needs the factor before anything is
// converted, does not log the unknown-unit warning a second time for the same rule.
func bitrateMultiplier(unit string) (int64, bool) {
	switch strings.ToLower(unit) {
	case bitrateUnitBps:
		return 1, true
	case bitrateUnitKbps:
		return KBPS, true
	case "mbps":
		return MBPS, true
	case "gbps":
		return GBPS, true
	}
	return 1, false
}

func handleDeviceGroupPost(devGroup *configmodels.DeviceGroups, prevDevGroup *configmodels.DeviceGroups) (int, error) {
	filter := bson.M{groupNameKey: devGroup.DeviceGroupName}
	devGroupDataBsonA := configmodels.ToBsonM(devGroup)
	result, err := dbadapter.CommonDBClient.RestfulAPIPost(devGroupDataColl, filter, devGroupDataBsonA)
	if err != nil {
		logger.DbLog.Errorf("failed to post device group data for %s: %+v", devGroup.DeviceGroupName, err)
		return http.StatusInternalServerError, err
	}
	logger.DbLog.Infof("DB operation result for device group %s: %v",
		devGroup.DeviceGroupName, result)

	statusCode, err := syncDeviceGroupSubscriber(devGroup, prevDevGroup)
	if err != nil {
		logger.WebUILog.Errorln(err.Error())
		return statusCode, err
	}
	logger.DbLog.Debugf("succeeded to post device group data for %s", devGroup.DeviceGroupName)
	return http.StatusOK, nil
}

// syncDeviceGroupSubscriber re-resolves the slice associations under rwLock rather than reusing a
// lookup done before the lock was acquired, so a concurrent slice POST/DELETE that changes an
// association cannot make this step act on a stale slice. It also re-validates every IMSI against
// every freshly-resolved associated slice's PLMN, since deviceGroupPostHelper's own check ran
// before this lock was held and before the device group document was written, so a concurrent
// slice update could otherwise attach a mismatched association in between.
//
// Provisioning itself still only targets one associated slice's S-NSSAI, same as before this
// feature: updatePolicyAndProvisionedData writes whole documents keyed by imsi (SM policy) or
// imsi+PLMN (AM/SM/SMF-selection provisioned data), so calling it once per slice would have the
// last slice's S-NSSAI silently replace every earlier one whenever two associated slices share a
// PLMN, rather than provisioning both. Supporting more than one S-NSSAI per (imsi, PLMN) needs
// those documents' keys/shapes to change, which is out of scope here.
func syncDeviceGroupSubscriber(devGroup *configmodels.DeviceGroups, prevDevGroup *configmodels.DeviceGroups) (int, error) {
	rwLock.Lock()
	defer rwLock.Unlock()
	associatedSlices, err := findSlicesByDeviceGroup(devGroup.DeviceGroupName)
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("failed to look up slices associated with device group %s: %w", devGroup.DeviceGroupName, err)
	}
	if len(associatedSlices) == 0 {
		logger.WebUILog.Infof("Device group %s not associated with any slice — skipping sync", devGroup.DeviceGroupName)
		return http.StatusOK, nil
	}

	for _, slice := range associatedSlices {
		mcc, mnc := slice.SiteInfo.Plmn.Mcc, slice.SiteInfo.Plmn.Mnc
		for _, imsi := range devGroup.Imsis {
			if !isValidImsiForPlmn(imsi, mcc, mnc) {
				return http.StatusBadRequest, fmt.Errorf("IMSI %s does not belong to PLMN mcc=%s, mnc=%s of Network Slice %s associated with device group %s", imsi, mcc, mnc, slice.SliceName, devGroup.DeviceGroupName)
			}
		}
	}

	slice := associatedSlices[0]
	logger.WebUILog.Infof("Device group %s is part of slice %s", devGroup.DeviceGroupName, slice.SliceName)
	mcc, mnc := slice.SiteInfo.Plmn.Mcc, slice.SiteInfo.Plmn.Mnc
	if slice.SliceId.Sst == "" {
		err = fmt.Errorf("missing SST in slice %s", slice.SliceName)
		logger.DbLog.Errorln(err)
		return http.StatusBadRequest, err
	}
	sVal, err := strconv.ParseUint(slice.SliceId.Sst, 10, 32)
	if err != nil {
		logger.DbLog.Errorf("could not parse SST %s", slice.SliceId.Sst)
		return http.StatusBadRequest, err
	}
	snssai := models.NewSnssai(int32(sVal))
	snssai.SetSd(slice.SliceId.Sd)
	var errorOccured bool
	dnnMap := make(map[string][]configmodels.DeviceGroupsIpDomainExpandedUeDnnQos)
	for _, ipDomain := range devGroup.IpDomainsExpanded {
		if ipDomain.UeDnnQos != nil {
			dnnMap[ipDomain.Dnn] = append(dnnMap[ipDomain.Dnn], *ipDomain.UeDnnQos)
		}
	}

	// Calculate the aggregatedQoS
	var allQosProfiles []configmodels.DeviceGroupsIpDomainExpandedUeDnnQos
	for _, qosList := range dnnMap {
		allQosProfiles = append(allQosProfiles, qosList...)
	}

	aggregatedQoS := aggregateQoS(allQosProfiles)
	for i, imsi := range devGroup.Imsis {
		/* update all current IMSIs */
		if subscriberAuthenticationDataGet("imsi-"+imsi) != nil {
			var gpsi string
			if devGroup.Msisdns != nil && i < len(devGroup.Msisdns) {
				gpsi = devGroup.Msisdns[i]
			}
			err = updatePolicyAndProvisionedData(
				imsi,
				gpsi,
				snssai,
				dnnMap,
				mcc,
				mnc,
				aggregatedQoS,
			)
			if err != nil {
				logger.DbLog.Errorf("updatePolicyAndProvisionedData failed for IMSI %s: %+v", imsi, err)
				errorOccured = true
			}
		}
	}
	// delete IMSI's that are removed
	dimsis := getDeletedImsisList(devGroup, prevDevGroup)
	for _, imsi := range dimsis {
		err = removeSubscriberEntriesRelatedToDeviceGroups(mcc, mnc, imsi)
		if err != nil {
			logger.ConfigLog.Errorln(err)
			errorOccured = true
		}
	}

	if errorOccured {
		return http.StatusInternalServerError, fmt.Errorf("syncDeviceGroupSubscriber failed, please check logs")
	}
	return http.StatusOK, nil
}

func handleDeviceGroupDelete(groupName string) error {
	rwLock.Lock()
	defer rwLock.Unlock()
	filter := bson.M{groupNameKey: groupName}
	err := dbadapter.CommonDBClient.RestfulAPIDeleteOne(devGroupDataColl, filter)
	if err != nil {
		logger.DbLog.Errorf("failed to delete device group data for %s: %+v", groupName, err)
		return err
	}
	logger.DbLog.Debugf("succeeded to device group data for %s", groupName)
	return nil
}

// getDeviceGroupByName returns (nil, nil) when no device group matches name, and (nil, err) when
// the lookup or its unmarshal failed -- callers must not treat a failure as "not found", since
// that silently skips PLMN validation and sync for a group that may well exist.
func getDeviceGroupByName(name string) (*configmodels.DeviceGroups, error) {
	filter := bson.M{groupNameKey: name}
	devGroupDataInterface, err := dbadapter.CommonDBClient.RestfulAPIGetOne(devGroupDataColl, filter)
	if err != nil {
		logger.DbLog.Warnln(err)
		return nil, err
	}
	if devGroupDataInterface == nil {
		return nil, nil
	}
	var devGroupData configmodels.DeviceGroups
	if err := json.Unmarshal(configmodels.MapToByte(devGroupDataInterface), &devGroupData); err != nil {
		logger.DbLog.Errorf("could not unmarshall device group %s", devGroupDataInterface)
		return nil, err
	}
	labelStoredDeviceGroupRatesAsBps(&devGroupData)
	return &devGroupData, nil
}

// labelStoredDeviceGroupRatesAsBps makes a stored group's unit describe the rates stored beside it.
//
// The rates in an IP domain are normalised to bps when the group is written, and every consumer of
// the stored group reads them that way -- backend/nfconfig converts them to a string with no
// reference to the unit at all. Groups written before the ingest path stored the unit to match
// still carry the one the operator posted, so a GET would return a bps value labelled Kbps, and
// posting that document back would multiply the rates again. aggregateQoS compares these units
// across IP domains, so a stale one also makes it report an inconsistency that no longer exists.
//
// Rewriting the label on the way out rather than the rows in place keeps the read path honest
// without a migration, and a group written since the ingest path started storing the unit is
// already bps, so this leaves it alone.
func labelStoredDeviceGroupRatesAsBps(devGroup *configmodels.DeviceGroups) {
	for i := range devGroup.IpDomainsExpanded {
		if devGroup.IpDomainsExpanded[i].UeDnnQos != nil {
			devGroup.IpDomainsExpanded[i].UeDnnQos.BitrateUnit = bitrateUnitBps
		}
	}
}

// findSlicesByDeviceGroup propagates a getSlices failure rather than reporting no associations, so
// a transient read failure cannot make a PLMN check silently pass for a group that is in fact
// associated with a slice.
func findSlicesByDeviceGroup(devGroupName string) ([]*configmodels.Slice, error) {
	allSlices, err := getSlices()
	if err != nil {
		return nil, err
	}
	var associatedSlices []*configmodels.Slice
	for _, slice := range allSlices {
		if slices.Contains(slice.SiteDeviceGroup, devGroupName) {
			logger.WebUILog.Infof("device Group [%s] is part of slice: %s", devGroupName, slice.SliceName)
			associatedSlices = append(associatedSlices, slice)
		}
	}
	return associatedSlices, nil
}
