// SPDX-FileCopyrightText: 2025 Canonical Ltd
//
// SPDX-License-Identifier: Apache-2.0
//

package nfconfig

import (
	"cmp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/omec-project/openapi/v2/nfConfigApi"
	"github.com/omec-project/webconsole/backend/logger"
	"github.com/omec-project/webconsole/configapi"
	"github.com/omec-project/webconsole/configmodels"
)

type accessAndMobilityKey struct {
	plmn    configmodels.SliceSiteInfoPlmn
	sliceId configmodels.SliceSliceId
}

type imsiQosConfig struct {
	imsis []string
	dnn   string
	qos   []nfConfigApi.ImsiQos
}

type inMemoryConfig struct {
	plmn              []nfConfigApi.PlmnId
	plmnSnssai        []nfConfigApi.PlmnSnssai
	accessAndMobility []nfConfigApi.AccessAndMobility
	sessionManagement []nfConfigApi.SessionManagement
	policyControl     []nfConfigApi.PolicyControl
	imsiQos           []imsiQosConfig
}

var defaultPccRule = nfConfigApi.NewPccRule(
	"DefaultRule",
	[]nfConfigApi.PccFlow{
		{
			Description: "permit out ip from any to assigned",
			Direction:   nfConfigApi.DIRECTION_BIDIRECTIONAL,
			Status:      nfConfigApi.STATUS_ENABLED,
		},
	},
	*nfConfigApi.NewPccQos(
		9,
		*nfConfigApi.NewArp(
			1,
			nfConfigApi.PREEMPTCAP_MAY_PREEMPT,
			nfConfigApi.PREEMPTVULN_PREEMPTABLE,
		),
	),
	255,
)

func (c *inMemoryConfig) syncPlmn(slices []configmodels.Slice) {
	plmnSet := make(map[string]struct{})
	newPlmnConfig := []nfConfigApi.PlmnId{}
	for _, s := range slices {
		plmn := *nfConfigApi.NewPlmnId(s.SiteInfo.Plmn.Mcc, s.SiteInfo.Plmn.Mnc)
		plmnKey := plmn.GetMcc() + ":" + plmn.GetMnc()
		if _, exists := plmnSet[plmnKey]; !exists {
			plmnSet[plmnKey] = struct{}{}
			newPlmnConfig = append(newPlmnConfig, plmn)
		}
	}

	sort.Slice(newPlmnConfig, func(i, j int) bool {
		if newPlmnConfig[i].GetMcc() != newPlmnConfig[j].GetMcc() {
			return newPlmnConfig[i].GetMcc() < newPlmnConfig[j].GetMcc()
		}
		return newPlmnConfig[i].GetMnc() < newPlmnConfig[j].GetMnc()
	})

	c.plmn = newPlmnConfig
	logger.NfConfigLog.Debugf("Updated PLMN in-memory configuration. New configuration: %+v", c.plmn)
}

func (c *inMemoryConfig) syncPlmnSnssai(slices []configmodels.Slice) {
	plmnMap := make(map[configmodels.SliceSiteInfoPlmn]map[configmodels.SliceSliceId]struct{})
	for _, s := range slices {
		plmn := s.SiteInfo.Plmn
		if plmnMap[plmn] == nil {
			plmnMap[plmn] = map[configmodels.SliceSliceId]struct{}{}
		}
		plmnMap[plmn][s.SliceId] = struct{}{}
	}

	c.plmnSnssai = convertPlmnMapToSortedList(plmnMap)
	logger.NfConfigLog.Debugf("Updated PLMN S-NSSAI in-memory configuration. New configuration: %+v", c.plmnSnssai)
}

func parseSnssaiFromSlice(sliceId configmodels.SliceSliceId) (nfConfigApi.Snssai, error) {
	val, err := strconv.ParseInt(sliceId.Sst, 10, 64)
	if err != nil {
		return *nfConfigApi.NewSnssaiWithDefaults(), err
	}

	snssai := nfConfigApi.NewSnssai(int32(val))
	if sliceId.Sd != "" {
		snssai.SetSd(sliceId.Sd)
	}
	return *snssai, nil
}

func convertPlmnMapToSortedList(plmnMap map[configmodels.SliceSiteInfoPlmn]map[configmodels.SliceSliceId]struct{}) []nfConfigApi.PlmnSnssai {
	newPlmnSnssaiConfig := []nfConfigApi.PlmnSnssai{}
	for plmn, snssaiSet := range plmnMap {
		snssaiList := make([]nfConfigApi.Snssai, 0, len(snssaiSet))
		for snssai := range snssaiSet {
			newSnssai, err := parseSnssaiFromSlice(snssai)
			if err != nil {
				logger.NfConfigLog.Warnf("Error parsing Snssai: %+v. Network slice `%+v` will be ignored", err, snssai)
				continue
			}
			snssaiList = append(snssaiList, newSnssai)
		}
		if len(snssaiList) == 0 {
			continue
		}
		plmnId := nfConfigApi.NewPlmnId(plmn.Mcc, plmn.Mnc)
		plmnSnssai := nfConfigApi.NewPlmnSnssai(*plmnId, snssaiList)
		newPlmnSnssaiConfig = append(newPlmnSnssaiConfig, *plmnSnssai)
	}
	sortPlmnSnssaiConfig(newPlmnSnssaiConfig)
	return newPlmnSnssaiConfig
}

func sortPlmnSnssaiConfig(plmnSnssai []nfConfigApi.PlmnSnssai) {
	sort.Slice(plmnSnssai, func(i, j int) bool {
		if plmnSnssai[i].PlmnId.GetMcc() != plmnSnssai[j].PlmnId.GetMcc() {
			return plmnSnssai[i].PlmnId.GetMcc() < plmnSnssai[j].PlmnId.GetMcc()
		}
		return plmnSnssai[i].PlmnId.GetMnc() < plmnSnssai[j].PlmnId.GetMnc()
	})

	for i := range plmnSnssai {
		sort.Slice(plmnSnssai[i].SNssaiList, func(a, b int) bool {
			s1 := plmnSnssai[i].SNssaiList[a]
			s2 := plmnSnssai[i].SNssaiList[b]
			if s1.GetSst() != s2.GetSst() {
				return s1.GetSst() < s2.GetSst()
			}
			if !s1.HasSd() && s2.HasSd() {
				return true
			}
			if s1.HasSd() && !s2.HasSd() {
				return false
			}
			if s1.HasSd() && s2.HasSd() {
				return s1.GetSd() < s2.GetSd()
			}
			return false
		})
	}
}

func (c *inMemoryConfig) syncAccessAndMobility(networkSlices []configmodels.Slice) {
	plmnSnssaiTacsMap := map[accessAndMobilityKey]map[string]struct{}{}
	for _, s := range networkSlices {
		accessAndMobilityTmp := accessAndMobilityKey{
			plmn:    s.SiteInfo.Plmn,
			sliceId: s.SliceId,
		}
		if plmnSnssaiTacsMap[accessAndMobilityTmp] != nil {
			logger.NfConfigLog.Warnf("Found duplicate Network slice `%+v` for PLMN `%+v`, merging TACs for Access and Mobility", s.SliceId, s.SiteInfo.Plmn)
		} else {
			plmnSnssaiTacsMap[accessAndMobilityTmp] = map[string]struct{}{}
		}
		for _, g := range s.SiteInfo.GNodeBs {
			tac := strconv.Itoa(int(g.Tac))
			plmnSnssaiTacsMap[accessAndMobilityTmp][tac] = struct{}{}
		}
	}
	c.accessAndMobility = convertPlmnSnssaiTacsMapToSortedList(plmnSnssaiTacsMap)
	logger.NfConfigLog.Debugf("Updated Access and Mobility in-memory configuration. New configuration: %+v", c.accessAndMobility)
}

func convertPlmnSnssaiTacsMapToSortedList(plmnSnssaiMap map[accessAndMobilityKey]map[string]struct{}) []nfConfigApi.AccessAndMobility {
	newAccessAndMobilityConfig := []nfConfigApi.AccessAndMobility{}
	for plmnSliceId, tacSet := range plmnSnssaiMap {
		plmnId := nfConfigApi.NewPlmnId(plmnSliceId.plmn.Mcc, plmnSliceId.plmn.Mnc)
		parsedSnssai, err := parseSnssaiFromSlice(plmnSliceId.sliceId)
		if err != nil {
			logger.NfConfigLog.Warnf("Error in parsing SNSSAI: %v. Network slice `%+v` will be ignored", err, plmnSliceId.sliceId)
			continue
		}
		accessAndMobility := nfConfigApi.NewAccessAndMobility(*plmnId, parsedSnssai)
		tacList := make([]string, 0, len(tacSet))
		for tac := range tacSet {
			tacList = append(tacList, tac)
		}
		accessAndMobility.Tacs = tacList
		newAccessAndMobilityConfig = append(newAccessAndMobilityConfig, *accessAndMobility)
	}
	sortAccessAndMobilityConfig(newAccessAndMobilityConfig)
	return newAccessAndMobilityConfig
}

func sortAccessAndMobilityConfig(accessAndMobility []nfConfigApi.AccessAndMobility) {
	sort.Slice(accessAndMobility, func(i, j int) bool {
		if accessAndMobility[i].PlmnId.GetMcc() != accessAndMobility[j].PlmnId.GetMcc() {
			return accessAndMobility[i].PlmnId.GetMcc() < accessAndMobility[j].PlmnId.GetMcc()
		}
		if accessAndMobility[i].PlmnId.GetMnc() != accessAndMobility[j].PlmnId.GetMnc() {
			return accessAndMobility[i].PlmnId.GetMnc() < accessAndMobility[j].PlmnId.GetMnc()
		}
		if accessAndMobility[i].Snssai.GetSst() != accessAndMobility[j].Snssai.GetSst() {
			return accessAndMobility[i].Snssai.GetSst() < accessAndMobility[j].Snssai.GetSst()
		}
		if accessAndMobility[i].Snssai.HasSd() != accessAndMobility[j].Snssai.HasSd() {
			return !accessAndMobility[i].Snssai.HasSd()
		}
		return accessAndMobility[i].Snssai.GetSd() < accessAndMobility[j].Snssai.GetSd()
	})
	for i := range accessAndMobility {
		slices.Sort(accessAndMobility[i].Tacs)
	}
}

func (c *inMemoryConfig) syncSessionManagement(slices []configmodels.Slice, deviceGroupMap map[string]configmodels.DeviceGroups) {
	sessionConfigs := make([]nfConfigApi.SessionManagement, 0, len(slices))

	for _, slice := range slices {
		session, ok := buildSessionManagementConfig(slice, deviceGroupMap)
		if ok {
			sessionConfigs = append(sessionConfigs, *session)
		}
	}

	sort.Slice(sessionConfigs, func(i, j int) bool {
		return sessionConfigs[i].GetSliceName() < sessionConfigs[j].GetSliceName()
	})

	c.sessionManagement = sessionConfigs
	logger.NfConfigLog.Debugf("updated Session Management configuration with %d slices: %+v", len(sessionConfigs), c.sessionManagement)
}

func buildSessionManagementConfig(slice configmodels.Slice, deviceGroupMap map[string]configmodels.DeviceGroups) (*nfConfigApi.SessionManagement, bool) {
	plmn := nfConfigApi.NewPlmnId(slice.SiteInfo.Plmn.Mcc, slice.SiteInfo.Plmn.Mnc)

	snssai, err := parseSnssaiFromSlice(slice.SliceId)
	if err != nil {
		logger.NfConfigLog.Errorf("invalid SNSSAI for slice %s: %+v", slice.SliceName, err)
		return nil, false
	}
	session := nfConfigApi.NewSessionManagement(slice.SliceName, *plmn, snssai)

	if ipDomains := extractIpDomains(slice.SiteDeviceGroup, deviceGroupMap); len(ipDomains) > 0 {
		session.SetIpDomain(ipDomains)
	}

	if upf := extractUpf(slice); upf != nil {
		session.SetUpf(*upf)
	}

	if gnbNames := extractGnbNames(slice); len(gnbNames) > 0 {
		session.SetGnbNames(gnbNames)
	}

	return session, true
}

func extractIpDomains(groupNames []string, deviceGroupMap map[string]configmodels.DeviceGroups) []nfConfigApi.IpDomain {
	ipDomains := make([]nfConfigApi.IpDomain, 0, len(groupNames))

	for _, name := range groupNames {
		dg, exists := deviceGroupMap[name]
		if !exists {
			logger.NfConfigLog.Warnf("Device group %s not found", name)
			continue
		}
		for _, ipDomainExp := range dg.IpDomainsExpanded {
			ip := nfConfigApi.NewIpDomain(
				ipDomainExp.Dnn,
				ipDomainExp.DnsPrimary,
				ipDomainExp.UeIpPool, // Now accessing the correct field from the slice element
				ipDomainExp.Mtu,
			)
			if ipDomainExp.PcscfPrimary != "" {
				ip.SetPcscfIpv4(ipDomainExp.PcscfPrimary)
			}
			ipDomains = append(ipDomains, *ip)
		}
	}
	return ipDomains
}

func extractUpf(slice configmodels.Slice) *nfConfigApi.Upf {
	upfMap := slice.SiteInfo.Upf
	if upfMap == nil {
		logger.NfConfigLog.Warnf("no UPF defined for slice %s", slice.SliceName)
		return nil
	}
	hostnameRaw, ok := upfMap["upf-name"]
	if !ok {
		logger.NfConfigLog.Warnf("missing UPF hostname for slice %s", slice.SliceName)
		return nil
	}
	hostname, ok := hostnameRaw.(string)
	if !ok || hostname == "" {
		logger.NfConfigLog.Warnf("invalid UPF hostname for slice %s: %v", slice.SliceName, hostnameRaw)
		return nil
	}
	upf := nfConfigApi.NewUpf(hostname)

	if portRaw, ok := upfMap["upf-port"]; ok {
		switch v := portRaw.(type) {
		case string:
			if port, err := strconv.ParseUint(v, 10, 16); err == nil {
				upf.SetPort(int32(port))
			} else {
				logger.NfConfigLog.Warnf("invalid UPF port for slice %s: %+v", slice.SliceName, err)
			}
		case float64:
			if v >= 0 && v <= 65535 {
				upf.SetPort(int32(v))
			} else {
				logger.NfConfigLog.Warnf("UPF port out of valid range (0-65535) for slice %s: %v", slice.SliceName, v)
			}
		case int:
			if v >= 0 && v <= 65535 {
				upf.SetPort(int32(v))
			} else {
				logger.NfConfigLog.Warnf("UPF port out of valid range (0-65535) for slice %s: %v", slice.SliceName, v)
			}
		default:
			logger.NfConfigLog.Warnf("UPF port should be a string or number for slice %s, got: %T", slice.SliceName, v)
		}
	}
	return upf
}

func extractGnbNames(slice configmodels.Slice) []string {
	names := make([]string, 0, len(slice.SiteInfo.GNodeBs))
	for _, gnb := range slice.SiteInfo.GNodeBs {
		names = append(names, gnb.Name)
	}
	slices.Sort(names)
	return names
}

func (c *inMemoryConfig) syncPolicyControl(slices []configmodels.Slice, deviceGroupMap map[string]configmodels.DeviceGroups) {
	policyControlConfigs := []nfConfigApi.PolicyControl{}

	for _, slice := range slices {
		policyControl, ok := buildPolicyControlConfig(slice, deviceGroupMap)
		if ok {
			policyControlConfigs = append(policyControlConfigs, *policyControl)
		}
	}
	sortPolicyControl(policyControlConfigs)
	c.policyControl = policyControlConfigs
	logger.NfConfigLog.Debugf("Updated Policy Control in-memory configuration. New configuration: %+v", c.policyControl)
}

func sortPolicyControl(policyControl []nfConfigApi.PolicyControl) {
	sort.Slice(policyControl, func(i, j int) bool {
		if policyControl[i].PlmnId.GetMcc() != policyControl[j].PlmnId.GetMcc() {
			return policyControl[i].PlmnId.GetMcc() < policyControl[j].PlmnId.GetMcc()
		}
		if policyControl[i].PlmnId.GetMnc() != policyControl[j].PlmnId.GetMnc() {
			return policyControl[i].PlmnId.GetMnc() < policyControl[j].PlmnId.GetMnc()
		}
		if policyControl[i].Snssai.GetSst() != policyControl[j].Snssai.GetSst() {
			return policyControl[i].Snssai.GetSst() < policyControl[j].Snssai.GetSst()
		}
		if policyControl[i].Snssai.HasSd() != policyControl[j].Snssai.HasSd() {
			return !policyControl[i].Snssai.HasSd()
		}
		return policyControl[i].Snssai.GetSd() < policyControl[j].Snssai.GetSd()
	})
}

func buildPolicyControlConfig(slice configmodels.Slice, deviceGroups map[string]configmodels.DeviceGroups) (*nfConfigApi.PolicyControl, bool) {
	plmn := nfConfigApi.NewPlmnId(slice.SiteInfo.Plmn.Mcc, slice.SiteInfo.Plmn.Mnc)

	snssai, err := parseSnssaiFromSlice(slice.SliceId)
	if err != nil {
		logger.NfConfigLog.Errorf("invalid SNSSAI for slice %s: %+v", slice.SliceName, err)
		return nil, false
	}
	pccRules := buildSlicePccRules(slice)
	dnns := getSupportedDnns(slice, deviceGroups)
	policyControl := nfConfigApi.NewPolicyControl(*plmn, snssai, dnns, pccRules)

	return policyControl, true
}

func buildSlicePccRules(slice configmodels.Slice) []nfConfigApi.PccRule {
	pccRules := []nfConfigApi.PccRule{}

	for _, ruleConfig := range slice.ApplicationFilteringRules {
		ruleId := ruleConfig.RuleName
		flows := buildPccFlows(ruleConfig)
		qos := buildPccQos(ruleConfig)
		precedence := ruleConfig.Priority

		pccRule := nfConfigApi.NewPccRule(ruleId, flows, qos, precedence)
		if ruleConfig.ChargingData != nil {
			pccRule.SetChargingData(buildChargingData(*ruleConfig.ChargingData))
		}
		pccRules = append(pccRules, *pccRule)
	}

	// If slice has no PCC rules, add a default one
	if len(pccRules) == 0 {
		pccRules = append(pccRules, *defaultPccRule)
	}
	sort.Slice(pccRules, func(i, j int) bool {
		if pccRules[i].Precedence != pccRules[j].Precedence {
			return pccRules[i].Precedence < pccRules[j].Precedence
		}
		return pccRules[i].RuleId < pccRules[j].RuleId
	})
	return pccRules
}

// buildChargingData serves what the operator set and nothing else: an online or offline flag left
// unset is served absent, not false. Served as false, a rule with neither flag set would carry
// online and offline both false, which TS 29.512 Table 5.6.2.11-1 NOTE 1 forbids, while the
// absence of both leaves the PDU session's default charging method in force.
func buildChargingData(chg configmodels.ChargingDataInfo) nfConfigApi.ChargingData {
	chargingData := nfConfigApi.NewChargingData()
	chargingData.SetRatingGroup(chg.RatingGroup)
	if chg.ServiceId != 0 {
		chargingData.SetServiceId(chg.ServiceId)
	}
	if chg.Online != nil {
		chargingData.SetOnline(*chg.Online)
	}
	if chg.Offline != nil {
		chargingData.SetOffline(*chg.Offline)
	}
	if chg.MeteringMethod != "" {
		chargingData.SetMeteringMethod(nfConfigApi.MeteringMethod(chg.MeteringMethod))
	}
	return *chargingData
}

func buildPccFlows(ruleConfig configmodels.SliceApplicationFilteringRules) []nfConfigApi.PccFlow {
	pccFlows := []nfConfigApi.PccFlow{}

	description := configapi.BuildSDFFilter(ruleConfig)
	var status nfConfigApi.Status
	if ruleConfig.Action == "deny" {
		status = nfConfigApi.STATUS_DISABLED
	} else {
		status = nfConfigApi.STATUS_ENABLED
	}

	flowInfo := nfConfigApi.NewPccFlow(
		description,
		nfConfigApi.DIRECTION_BIDIRECTIONAL,
		status,
	)

	pccFlows = append(pccFlows, *flowInfo)
	return pccFlows
}

func getSupportedDnns(slice configmodels.Slice, deviceGroups map[string]configmodels.DeviceGroups) []string {
	dnns := []string{}

	for _, dgName := range slice.SiteDeviceGroup {
		deviceGroup, exists := deviceGroups[dgName]
		if !exists {
			logger.NfConfigLog.Warnf("DeviceGroup %s not found", dgName)
			continue
		}
		for _, ipDomainExp := range deviceGroup.IpDomainsExpanded {
			dnn := ipDomainExp.Dnn
			dnns = append(dnns, dnn)
		}
	}
	// Device groups of the same slice may serve the same DNN (e.g. one group per class of
	// devices, each with its own UE IP pool), but the slice supports each DNN once. DNNs are
	// case-insensitive (TS 29.571 clause 5.3.2, TS 23.003 clause 9.1), so "internet" and
	// "Internet" are one DNN: sorting by the folded name, then by the name itself, keeps the
	// same spelling of it whatever order the groups come in.
	slices.SortFunc(dnns, func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a), strings.ToLower(b)), cmp.Compare(a, b))
	})
	return slices.CompactFunc(dnns, strings.EqualFold)
}

func buildPccQos(ruleConfig configmodels.SliceApplicationFilteringRules) nfConfigApi.PccQos {
	pccQos := nfConfigApi.NewPccQos(
		ruleConfig.TrafficClass.Qci,
		*nfConfigApi.NewArp(
			ruleConfig.TrafficClass.Arp,
			nfConfigApi.PREEMPTCAP_MAY_PREEMPT,
			nfConfigApi.PREEMPTVULN_PREEMPTABLE,
		),
	)
	if ruleConfig.AppMbrUplink != 0 {
		pccQos.SetMaxBrUl(configapi.ConvertToString(uint64(ruleConfig.AppMbrUplink)))
	}
	if ruleConfig.AppMbrDownlink != 0 {
		pccQos.SetMaxBrDl(configapi.ConvertToString(uint64(ruleConfig.AppMbrDownlink)))
	}
	if ruleConfig.AppGbrUplink != 0 {
		pccQos.SetGbrUl(configapi.ConvertToString(uint64(ruleConfig.AppGbrUplink)))
	}
	if ruleConfig.AppGbrDownlink != 0 {
		pccQos.SetGbrDl(configapi.ConvertToString(uint64(ruleConfig.AppGbrDownlink)))
	}
	return *pccQos
}

func (c *inMemoryConfig) syncImsiQos(deviceGroupMap map[string]configmodels.DeviceGroups) {
	imsiQosConfigs := []imsiQosConfig{}

	for _, dg := range deviceGroupMap {
		if len(dg.IpDomainsExpanded) == 0 {
			continue
		}

		for _, ipDom := range dg.IpDomainsExpanded {
			imsiQos, ok := extractQosConfigFromIpDomain(ipDom)
			if !ok {
				continue
			}

			imsiQosConfigs = append(imsiQosConfigs, imsiQosConfig{
				imsis: dg.Imsis,
				dnn:   ipDom.Dnn,
				qos:   []nfConfigApi.ImsiQos{imsiQos},
			})
		}
	}

	sort.Slice(imsiQosConfigs, func(i, j int) bool {
		return imsiQosConfigs[i].dnn < imsiQosConfigs[j].dnn
	})

	c.imsiQos = imsiQosConfigs

	logger.NfConfigLog.Debugf(
		"Updated IMSI QoS in-memory configuration. New configuration: %+v",
		c.imsiQos,
	)
}

func extractQosConfigFromIpDomain(ipDomain configmodels.DeviceGroupsIpDomainExpanded) (nfConfigApi.ImsiQos, bool) {
	if ipDomain.UeDnnQos == nil || ipDomain.UeDnnQos.TrafficClass == nil {
		return nfConfigApi.ImsiQos{}, false
	}

	// This reads storage directly rather than through configapi's ingest path, so a rate left over
	// from before that path validated it -- e.g. the math.MaxInt64 the old clamp wrote -- is bounded
	// here rather than rendered as a string no consumer can parse.
	qos := nfConfigApi.NewImsiQos(
		configapi.ConvertToString(uint64(configapi.ClampDeviceGroupBitrateBps(ipDomain.UeDnnQos.DnnMbrUplink))),
		configapi.ConvertToString(uint64(configapi.ClampDeviceGroupBitrateBps(ipDomain.UeDnnQos.DnnMbrDownlink))),
		ipDomain.UeDnnQos.TrafficClass.Qci,
		ipDomain.UeDnnQos.TrafficClass.Arp,
	)

	return *qos, true
}
