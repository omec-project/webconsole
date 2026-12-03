// Copyright (c) 2026 Intel Corporation
// Copyright 2025 Canonical Ltd.
// SPDX-License-Identifier: Apache-2.0

package configapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/omec-project/openapi/v2/models"
	"github.com/omec-project/webconsole/backend/factory"
	"github.com/omec-project/webconsole/backend/logger"
	"github.com/omec-project/webconsole/configmodels"
	"github.com/omec-project/webconsole/dbadapter"
	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	testSliceName   = "slice1"
	bitrateUnitMbps = "Mbps"
	bitrateUnitGbps = "Gbps"
)

var execCommandTimesCalled = 0

func networkSlice(name string) configmodels.Slice {
	return networkSliceWithGnbParams(name, "demo-gnb1", 1)
}

func networkSliceWithGnbParams(name string, gnbName string, gnbTac int32) configmodels.Slice {
	upf := make(map[string]any, 0)
	upf["upf-name"] = "upf"
	upf["upf-port"] = "8805"
	plmn := configmodels.SliceSiteInfoPlmn{
		Mcc: "208",
		Mnc: "93",
	}
	gnodeb := configmodels.SliceSiteInfoGNodeBs{
		Name: gnbName,
		Tac:  gnbTac,
	}
	slice_id := configmodels.SliceSliceId{
		Sst: "1",
		Sd:  "010203",
	}
	site_info := configmodels.SliceSiteInfo{
		SiteName: demoSiteName,
		Plmn:     plmn,
		GNodeBs:  []configmodels.SliceSiteInfoGNodeBs{gnodeb},
		Upf:      upf,
	}
	slice := configmodels.Slice{
		SliceName:       name,
		SliceId:         slice_id,
		SiteDeviceGroup: []string{testGroupName, "group2"},
		SiteInfo:        site_info,
	}
	return slice
}

type NetworkSliceMockDBClient struct {
	dbadapter.DBInterface
	slices   []configmodels.Slice
	postData []map[string]any
	putData  []map[string]any
	err      error
}

func (db *NetworkSliceMockDBClient) RestfulAPIGetOne(coll string, filter bson.M) (map[string]any, error) {
	if db.err != nil {
		return nil, db.err
	}
	// Other collections (e.g. devGroupDataColl, looked up when syncing a slice's device groups)
	// must not be answered with slice documents, which cannot unmarshal as anything else.
	if coll != sliceDataColl || len(db.slices) == 0 {
		return nil, nil
	}
	ns := configmodels.ToBsonM(db.slices[0])
	if ns == nil {
		logger.DbLog.Fatalln("failed to convert network slice to BsonM")
	}
	return ns, nil
}

func (db *NetworkSliceMockDBClient) RestfulAPIGetMany(coll string, filter bson.M) ([]map[string]any, error) {
	if db.err != nil {
		return nil, db.err
	}
	if coll != sliceDataColl {
		return nil, nil
	}
	var results []map[string]any
	for _, s := range db.slices {
		ns := configmodels.ToBsonM(s)
		if ns == nil {
			logger.DbLog.Fatalln("failed to convert network slice to BsonM")
		}
		results = append(results, ns)
	}
	return results, db.err
}

func (db *NetworkSliceMockDBClient) RestfulAPIPost(collName string, filter bson.M, postData map[string]any) (bool, error) {
	params := map[string]any{
		collKey:   collName,
		filterKey: filter,
		dataKey:   postData,
	}
	db.postData = append(db.postData, params)
	return true, nil
}

func (db *NetworkSliceMockDBClient) RestfulAPIPutOne(collName string, filter bson.M, putData map[string]any) (bool, error) {
	params := map[string]any{
		collKey:   collName,
		filterKey: filter,
		dataKey:   putData,
	}
	db.putData = append(db.putData, params)
	return true, db.err
}

func TestGetNetworkSlices(t *testing.T) {
	tests := []struct {
		name             string
		configuredSlices []configmodels.Slice
		expectedCode     int
		expectedResult   []string
	}{
		{
			name:             "No network slices return empty list",
			configuredSlices: []configmodels.Slice{},
			expectedCode:     http.StatusOK,
			expectedResult:   []string{},
		},
		{
			name: "One network slice returns a list with one name",
			configuredSlices: []configmodels.Slice{
				networkSlice(testSliceName),
			},
			expectedCode:   http.StatusOK,
			expectedResult: []string{testSliceName},
		},
		{
			name: "Many slices returns a list with many slices names",
			configuredSlices: []configmodels.Slice{
				networkSlice(testSliceName),
				networkSlice("slice2"),
				networkSlice("slice3"),
			},
			expectedCode:   http.StatusOK,
			expectedResult: []string{testSliceName, "slice2", "slice3"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()

			dbadapter.CommonDBClient = &NetworkSliceMockDBClient{
				slices: tc.configuredSlices,
			}
			GetNetworkSlices(c)
			resp := w.Result()

			if resp.StatusCode != tc.expectedCode {
				t.Errorf("expected StatusCode %d, got %d", tc.expectedCode, resp.StatusCode)
			}
			bodyBytes, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("failed to read response body: %v", err)
			}
			var actual []string
			if err := json.Unmarshal(bodyBytes, &actual); err != nil {
				t.Fatalf("failed to unmarshal response body: %v", err)
			}
			expected := tc.expectedResult
			if !reflect.DeepEqual(expected, actual) {
				t.Errorf("expected %+v, got %+v", expected, actual)
			}
		})
	}
}

func TestGetNetworkSliceByName_NetworkSliceDoesNotExist(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()

	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{
		slices: []configmodels.Slice{},
	}
	c.Params = append(c.Params, gin.Param{Key: sliceNameKey, Value: testSliceName})
	GetNetworkSliceByName(c)
	resp := w.Result()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected StatusCode %d, got %d", http.StatusNotFound, resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read response body: %v", err)
	}
	if string(bodyBytes) != "null" {
		t.Errorf("expected body 'null', got: %v", string(bodyBytes))
	}
}

func TestGetNetworkSliceByName_DBError(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()

	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{
		err: fmt.Errorf("mock error"),
	}
	c.Params = append(c.Params, gin.Param{Key: sliceNameKey, Value: testSliceName})
	GetNetworkSliceByName(c)
	resp := w.Result()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected StatusCode %d, got %d", http.StatusInternalServerError, resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read response body: %v", err)
	}
	var actual map[string]string
	if err := json.Unmarshal(bodyBytes, &actual); err != nil {
		t.Fatalf("failed to unmarshal JSON: %v", err)
	}

	expected := map[string]string{errorKey: errMsgRetrieveNetworkSlice}
	if !reflect.DeepEqual(expected, actual) {
		t.Errorf("expected response body %v, got %v", expected, actual)
	}
}

func TestGetNetworkSliceByName_NetworkSliceExists(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{
		slices: []configmodels.Slice{networkSlice(testSliceName)},
	}
	c.Params = append(c.Params, gin.Param{Key: sliceNameKey, Value: testSliceName})
	GetNetworkSliceByName(c)
	resp := w.Result()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected StatusCode %d, got %d", http.StatusOK, resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read response body: %v", err)
	}
	var actual configmodels.Slice
	if err := json.Unmarshal(bodyBytes, &actual); err != nil {
		t.Fatalf("failed to unmarshal response body: %v", err)
	}
	expected := networkSlice(testSliceName)
	if !reflect.DeepEqual(expected, actual) {
		t.Errorf("expected %+v, got %+v", expected, actual)
	}
}

func mockExecCommand(command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestExecCommandHelper", "--", "YOUR COMMAND"}
	cs = append(cs, args...)
	cmd := exec.CommandContext(context.Background(), os.Args[0], cs...)
	execCommandTimesCalled += 1
	return cmd
}

func Test_sendPebbleNotification_on_when_handleNetworkSlicePost(t *testing.T) {
	execCommand = mockExecCommand
	defer func() { execCommand = exec.Command }()

	origSync := syncSubscribersOnSliceCreateOrUpdate
	syncSubscribersOnSliceCreateOrUpdate = func(_, _ configmodels.Slice) (int, error) {
		return http.StatusOK, nil
	}
	defer func() { syncSubscribersOnSliceCreateOrUpdate = origSync }()

	numPebbleNotificationsSent := execCommandTimesCalled

	slice := networkSlice(testSliceName)
	prevSlice := configmodels.Slice{}

	factory.WebUIConfig.Configuration.SendPebbleNotifications = true
	originalDBClient := dbadapter.CommonDBClient
	defer func() {
		dbadapter.CommonDBClient = originalDBClient
	}()
	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}

	statusCode, err := handleNetworkSlicePost(slice, prevSlice)
	if err != nil {
		t.Errorf("could not handle network slice post: %+v statusCode: %d", err, statusCode)
	}
	if execCommandTimesCalled != numPebbleNotificationsSent+1 {
		t.Errorf("unexpected number of Pebble notifications: %v. Should be: %v", execCommandTimesCalled, numPebbleNotificationsSent+1)
	}
}

func Test_sendPebbleNotification_off_when_handleNetworkSlicePost(t *testing.T) {
	execCommand = mockExecCommand
	defer func() { execCommand = exec.Command }()
	execCommandTimesCalled = 0

	origSync := syncSubscribersOnSliceCreateOrUpdate
	syncSubscribersOnSliceCreateOrUpdate = func(_, _ configmodels.Slice) (int, error) {
		return http.StatusOK, nil
	}
	defer func() { syncSubscribersOnSliceCreateOrUpdate = origSync }()

	factory.WebUIConfig = &factory.Config{
		Configuration: &factory.Configuration{
			SendPebbleNotifications: false,
		},
	}

	slice := configmodels.Slice{SliceName: testSliceName}
	prevSlice := configmodels.Slice{}
	originalDBClient := dbadapter.CommonDBClient
	defer func() {
		dbadapter.CommonDBClient = originalDBClient
	}()
	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}

	statusCode, err := handleNetworkSlicePost(slice, prevSlice)
	if err != nil {
		t.Errorf("handleNetworkSlicePost returned error: %+v statusCode: %d", err, statusCode)
	}

	if execCommandTimesCalled != 0 {
		t.Errorf("expected 0 Pebble notifications, but got %v", execCommandTimesCalled)
	}
}

// The authoritative PLMN recheck must run for every device group attached to the slice, not only
// ones with IP domain config: IMSIs are independent of IpDomainsExpanded, so skipping a group with
// no IP domains configured would let a mismatched IMSI slip past this race-condition recheck.
func TestSyncSubscribersOnSliceCreateOrUpdate_RejectsImsiMismatchOnGroupWithNoIpDomains(t *testing.T) {
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()

	mismatchedGroup := configmodels.DeviceGroups{
		DeviceGroupName: testGroupName,
		Imsis:           []string{"999990000000001"}, // does not match the slice's PLMN (208/93)
	}
	dbadapter.CommonDBClient = &DeviceGroupMockDBClient{configuredDeviceGroups: []configmodels.DeviceGroups{mismatchedGroup}}

	slice := networkSlice(testSliceName)
	slice.SiteDeviceGroup = []string{testGroupName}

	statusCode, err := syncSubscribersOnSliceCreateOrUpdate(slice, configmodels.Slice{})
	if err == nil {
		t.Fatal("expected an error for the mismatched IMSI, got nil")
	}
	if statusCode != http.StatusBadRequest {
		t.Errorf("expected %d, got %d: %v", http.StatusBadRequest, statusCode, err)
	}
}

func Test_handleNetworkSlicePost(t *testing.T) {
	networkSlices := []configmodels.Slice{
		networkSlice(testSliceName),
		networkSlice("slice2"),
		networkSlice("slice_no_gnodeb"),
		networkSlice("slice_no_device_groups"),
	}
	networkSlices[2].SiteInfo.GNodeBs = []configmodels.SliceSiteInfoGNodeBs{}
	networkSlices[3].SiteDeviceGroup = []string{}

	for _, testSlice := range networkSlices {
		ts := testSlice

		t.Run(ts.SliceName, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() {
				dbadapter.CommonDBClient = originalDBClient
			}()
			mock := &NetworkSliceMockDBClient{slices: []configmodels.Slice{ts}}
			dbadapter.CommonDBClient = mock

			statusCode, err := handleNetworkSlicePost(ts, ts)
			if err != nil {
				t.Fatalf("handleNetworkSlicePost returned error: %+v status code: %d", err, statusCode)
			}

			if len(mock.postData) == 0 {
				t.Fatal("expected a post operation but none was recorded")
			}

			if mock.postData[0][collKey] != sliceDataColl {
				t.Errorf("expected collection %v, got %v", sliceDataColl, mock.postData[0][collKey])
			}

			expectedFilter := bson.M{sliceNameKey: ts.SliceName}
			if !reflect.DeepEqual(mock.postData[0][filterKey], expectedFilter) {
				t.Errorf("expected filter %v, got %v", expectedFilter, mock.postData[0][filterKey])
			}

			result := mock.postData[0][dataKey].(map[string]any)
			bytes, err := json.Marshal(result)
			if err != nil {
				t.Fatalf("Failed to marshal result data: %v", err)
			}
			var resultSlice configmodels.Slice
			if err := json.Unmarshal(bytes, &resultSlice); err != nil {
				t.Fatalf("Failed to unmarshal result data: %v", err)
			}
			if !reflect.DeepEqual(resultSlice, ts) {
				t.Errorf("expected slice %v, got %v", ts, resultSlice)
			}
		})
	}
}

func TestNetworkSlicePostHandler_NetworkSliceNameValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	testCases := []struct {
		name         string
		route        string
		expectedCode int
	}{
		{
			name:         "Network Slice invalid name (invalid token)",
			route:        "/config/v1/network-slice/invalid&name",
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Network Slice invalid name (invalid length)",
			route:        "/config/v1/network-slice/" + genLongString(257),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Network Slice valid name",
			route:        "/config/v1/network-slice/slice1",
			expectedCode: http.StatusOK,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			if tc.expectedCode == http.StatusOK {
				dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}
			}
			jsonBody, err := json.Marshal(networkSlice("name"))
			if err != nil {
				t.Fatalf("failed to marshal device group %v", err)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, tc.route, bytes.NewReader(jsonBody))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)
			if tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`", tc.expectedCode, w.Code)
			}
		})
	}
}

// A slice with no device groups never reaches the PLMN check inside
// validateDeviceGroupsBelongToPlmn, so an incomplete PLMN must be rejected independently of
// whether the slice has any device groups to iterate.
func TestNetworkSlicePostHandler_RejectsIncompletePlmnWithNoDeviceGroups(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	slice := networkSlice(testSliceName)
	slice.SiteDeviceGroup = nil
	slice.SiteInfo.Plmn = configmodels.SliceSiteInfoPlmn{Mcc: "208", Mnc: ""}

	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	mock := &NetworkSliceMockDBClient{}
	dbadapter.CommonDBClient = mock

	jsonBody, err := json.Marshal(slice)
	if err != nil {
		t.Fatalf("failed to marshal network slice: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected `%d`, got `%d`: %s", http.StatusBadRequest, w.Code, w.Body.String())
	}
	if len(mock.postData) != 0 {
		t.Errorf("expected the incomplete PLMN to be rejected before any write, got %d posted documents", len(mock.postData))
	}
}

// SlicePlmnValidationMockDBClient answers slice and device group lookups by collection, unlike
// NetworkSliceMockDBClient which always returns the same stored slice regardless of collection.
type SlicePlmnValidationMockDBClient struct {
	dbadapter.DBInterface
	deviceGroups map[string]configmodels.DeviceGroups
	postData     []map[string]any
	err          error
}

func (db *SlicePlmnValidationMockDBClient) RestfulAPIGetOne(coll string, filter bson.M) (map[string]any, error) {
	if db.err != nil {
		return nil, db.err
	}
	if coll != devGroupDataColl {
		return nil, nil
	}
	name, _ := filter[groupNameKey].(string)
	dg, ok := db.deviceGroups[name]
	if !ok {
		return nil, nil
	}
	return configmodels.ToBsonM(dg), nil
}

func (db *SlicePlmnValidationMockDBClient) RestfulAPIPost(collName string, filter bson.M, postData map[string]any) (bool, error) {
	db.postData = append(db.postData, map[string]any{collKey: collName, filterKey: filter, dataKey: postData})
	return true, nil
}

// Subscriber DB records are keyed by (imsi, PLMN). Accepting a PLMN change on an existing slice
// would leave the old records in place and post new ones under the new PLMN, duplicating every
// subscriber in the slice's device groups instead of moving them
func TestNetworkSlicePostHandler_RejectsPlmnChangeOnExistingSlice(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	existing := networkSlice(testSliceName)
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	mock := &NetworkSliceMockDBClient{slices: []configmodels.Slice{existing}}
	dbadapter.CommonDBClient = mock

	updated := networkSlice(testSliceName)
	updated.SiteInfo.Plmn.Mcc = "123"
	updated.SiteInfo.Plmn.Mnc = "45"
	jsonBody, err := json.Marshal(updated)
	if err != nil {
		t.Fatalf("failed to marshal network slice: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected `%d`, got `%d`: %s", http.StatusBadRequest, w.Code, w.Body.String())
	}
	if len(mock.postData) != 0 {
		t.Errorf("expected the PLMN change to be rejected before any write, got %d posted documents", len(mock.postData))
	}
}

// A slice that never had device groups attached could not have synced a subscriber under its
// zero-value PLMN, since syncSubscribersOnSliceCreateOrUpdate only ever provisions device groups
// attached to the slice, so assigning a real PLMN in that case is safe.
func TestNetworkSlicePostHandler_AllowsPlmnAssignmentWhenSliceHadNoDeviceGroups(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	existing := networkSlice(testSliceName)
	existing.SiteInfo.Plmn = configmodels.SliceSiteInfoPlmn{}
	existing.SiteDeviceGroup = nil
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	mock := &NetworkSliceMockDBClient{slices: []configmodels.Slice{existing}}
	dbadapter.CommonDBClient = mock

	updated := networkSlice(testSliceName)
	updated.SiteDeviceGroup = nil
	jsonBody, err := json.Marshal(updated)
	if err != nil {
		t.Fatalf("failed to marshal network slice: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected `%d`, got `%d`: %s", http.StatusOK, w.Code, w.Body.String())
	}
}

// A zero-value PLMN does not mean no subscriber was ever synced under it:
// syncSubscribersOnSliceCreateOrUpdate uses mcc+mnc as the serving PLMN key even when both are
// empty, so a slice that already had device groups attached can already have subscriber records
// filed under that empty key. Assigning a real PLMN must still be rejected in that case, same as
// any other PLMN change, to avoid duplicating those records under the new PLMN.
func TestNetworkSlicePostHandler_RejectsPlmnAssignmentWhenSliceHadDeviceGroups(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	existing := networkSlice(testSliceName)
	existing.SiteInfo.Plmn = configmodels.SliceSiteInfoPlmn{}
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	mock := &NetworkSliceMockDBClient{slices: []configmodels.Slice{existing}}
	dbadapter.CommonDBClient = mock

	updated := networkSlice(testSliceName)
	jsonBody, err := json.Marshal(updated)
	if err != nil {
		t.Fatalf("failed to marshal network slice: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected `%d`, got `%d`: %s", http.StatusBadRequest, w.Code, w.Body.String())
	}
	if len(mock.postData) != 0 {
		t.Errorf("expected the PLMN assignment to be rejected before any write, got %d posted documents", len(mock.postData))
	}
}

// The first digits of an IMSI are its home PLMN, so a device group carrying a subscriber from a
// different PLMN must not be attached to a slice - it would file that subscriber's records under
// a serving PLMN it does not belong to.
func TestNetworkSlicePostHandler_RejectsDeviceGroupImsiNotMatchingPlmn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	mock := &SlicePlmnValidationMockDBClient{
		deviceGroups: map[string]configmodels.DeviceGroups{
			testGroupName: {
				DeviceGroupName: testGroupName,
				Imsis:           []string{"999990000000001"},
			},
		},
	}
	dbadapter.CommonDBClient = mock

	slice := networkSlice(testSliceName)
	slice.SiteDeviceGroup = []string{testGroupName}
	jsonBody, err := json.Marshal(slice)
	if err != nil {
		t.Fatalf("failed to marshal network slice: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected `%d`, got `%d`: %s", http.StatusBadRequest, w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "999990000000001") {
		t.Errorf("expected error to mention the mismatched IMSI, got `%s`", w.Body.String())
	}
	if len(mock.postData) != 0 {
		t.Errorf("expected the mismatch to be rejected before any write, got %d posted documents", len(mock.postData))
	}
}

// A transient database failure while validating a slice's device groups is not the client's
// fault and must not be reported as one: the request may be perfectly valid, and mapping it to
// 400 would prevent a caller from distinguishing a bad request from a server-side outage.
func TestNetworkSlicePostHandler_ReturnsServerErrorOnDeviceGroupLookupFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	dbadapter.CommonDBClient = &SlicePlmnValidationMockDBClient{
		err: fmt.Errorf("db unavailable"),
	}

	slice := networkSlice(testSliceName)
	slice.SiteDeviceGroup = []string{testGroupName}
	jsonBody, err := json.Marshal(slice)
	if err != nil {
		t.Fatalf("failed to marshal network slice: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected `%d`, got `%d`: %s", http.StatusInternalServerError, w.Code, w.Body.String())
	}
}

func TestNetworkSlicePostHandler_NetworkSliceGnbTacValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	testCases := []struct {
		name          string
		route         string
		inputData     configmodels.Slice
		expectedCode  int
		expectedError string
	}{
		{
			name:          "Network Slice invalid gNB name",
			route:         "/config/v1/network-slice/slice-1",
			inputData:     networkSliceWithGnbParams("slice-1", "", 3),
			expectedCode:  http.StatusBadRequest,
			expectedError: "invalid gNB name",
		},
		{
			name:          "Network Slice invalid gNB TAC",
			route:         "/config/v1/network-slice/slice-1",
			inputData:     networkSliceWithGnbParams("slice-1", "valid-gnb", 0),
			expectedCode:  http.StatusBadRequest,
			expectedError: "invalid TAC",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			jsonBody, err := json.Marshal(tc.inputData)
			if err != nil {
				t.Fatalf("failed to marshal device group %v", err)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, tc.route, bytes.NewReader(jsonBody))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)
			if tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`", tc.expectedCode, w.Code)
			}
			if !strings.Contains(w.Body.String(), tc.expectedError) {
				t.Errorf("expected body to contain error about  `%v`, got `%v`", tc.expectedError, w.Body.String())
			}
		})
	}
}

func TestAggregateQoS_SumsCorrectly(t *testing.T) {
	qosList := []configmodels.DeviceGroupsIpDomainExpandedUeDnnQos{
		{
			DnnMbrUplink:   100,
			DnnMbrDownlink: 200,
			BitrateUnit:    bitrateUnitMbps,
			TrafficClass:   &configmodels.TrafficClassInfo{Qci: 9},
		},
		{
			DnnMbrUplink:   50,
			DnnMbrDownlink: 75,
			BitrateUnit:    bitrateUnitMbps,
			TrafficClass:   &configmodels.TrafficClassInfo{Qci: 5},
		},
	}

	result := aggregateQoS(qosList)

	if result.DnnMbrUplink != 150 {
		t.Fatalf("expected UL 150, got %d", result.DnnMbrUplink)
	}
	if result.DnnMbrDownlink != 275 {
		t.Fatalf("expected DL 275, got %d", result.DnnMbrDownlink)
	}

	if result.TrafficClass == nil || result.TrafficClass.Qci != 5 {
		t.Fatalf("expected the Non-GBR 5QI with the higher priority to win (5), got %v", result.TrafficClass)
	}

	if result.BitrateUnit != bitrateUnitMbps {
		t.Fatalf("expected BitrateUnit Mbps, got %s", result.BitrateUnit)
	}
}

// The aggregate's traffic class becomes the subscribed default 5QI, which shall be Non-GBR
// (TS 23.501 clause 5.7.2.7) and is chosen by the priority level of Table 5.7.4-1, not by the 5QI
// number.
func TestAggregateQoS_DefaultTrafficClass(t *testing.T) {
	testCases := []struct {
		name     string
		qcis     []int32
		expected int32
	}{
		{"a GBR 5QI never beats a Non-GBR one", []int32{9, 2}, 9},
		{"a GBR 5QI listed first is replaced", []int32{1, 8}, 8},
		{"a delay-critical GBR 5QI never beats a Non-GBR one", []int32{82, 9}, 9},
		{"priority level, not the 5QI number, orders them", []int32{5, 69}, 69},
		{"the same level falls to the lower number", []int32{10, 9}, 9},
		{"the same level is independent of the order", []int32{9, 10}, 9},
		{"only GBR 5QIs keeps the lower number as before", []int32{4, 2}, 2},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var qosList []configmodels.DeviceGroupsIpDomainExpandedUeDnnQos
			for _, qci := range tc.qcis {
				qosList = append(qosList, configmodels.DeviceGroupsIpDomainExpandedUeDnnQos{
					TrafficClass: &configmodels.TrafficClassInfo{Qci: qci},
				})
			}
			result := aggregateQoS(qosList)
			if result.TrafficClass == nil || result.TrafficClass.Qci != tc.expected {
				t.Errorf("expected 5QI %d, got %+v", tc.expected, result.TrafficClass)
			}
		})
	}
}

func TestAggregateQoS_MixedUnits(t *testing.T) {
	qosList := []configmodels.DeviceGroupsIpDomainExpandedUeDnnQos{
		{DnnMbrUplink: 10, BitrateUnit: ""},
		{DnnMbrUplink: 20, BitrateUnit: "Kbps"},
		{DnnMbrUplink: 30, BitrateUnit: ""},
	}

	result := aggregateQoS(qosList)
	if result.BitrateUnit != "Kbps" {
		t.Fatalf("expected first non-empty unit 'Kbps', got %s", result.BitrateUnit)
	}
	if result.DnnMbrUplink != 60 {
		t.Fatalf("expected UL 60, got %d", result.DnnMbrUplink)
	}
}

// The aggregate is served the same way a single rate is, so it has the same ceiling, and it is the
// one place a sum can exceed what each rate was validated against on its own. It can also be
// reached from below: a group written before the rates were bounded holds the math.MaxInt64 the old
// ingest path clamped a negative rate to, and adding two of those plainly gives -2, which
// ConvertToString serves as "18446744073709551614 bps".
func TestAggregateQoS_SaturatesInsteadOfWrapping(t *testing.T) {
	testCases := []struct {
		name     string
		rates    []int64
		expected int64
	}{
		{"two rates that each fit but do not together", []int64{40000 * GBPS, 40000 * GBPS}, maxDeviceGroupBitrateBps},
		{"two device groups written before the rates were bounded", []int64{math.MaxInt64, math.MaxInt64}, maxDeviceGroupBitrateBps},
		{"rates that fit are left alone", []int64{10 * GBPS, 20 * GBPS}, 30 * GBPS},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var qosList []configmodels.DeviceGroupsIpDomainExpandedUeDnnQos
			for _, rate := range tc.rates {
				qosList = append(qosList, configmodels.DeviceGroupsIpDomainExpandedUeDnnQos{
					DnnMbrUplink:   rate,
					DnnMbrDownlink: rate,
					BitrateUnit:    bitrateUnitBps,
				})
			}
			result := aggregateQoS(qosList)
			if result.DnnMbrUplink != tc.expected || result.DnnMbrDownlink != tc.expected {
				t.Errorf("aggregate = %d/%d, want %d", result.DnnMbrUplink, result.DnnMbrDownlink, tc.expected)
			}
			// The point of the bound is the string, so assert on that rather than only the number:
			// a rate past it is rendered in bps, which nas's Session-AMBR converter reads as "unit
			// not used" with a numeral that does not parse.
			if served := ConvertToString(uint64(result.DnnMbrUplink)); strings.HasSuffix(served, " bps") {
				t.Errorf("the aggregate is served as %q, which no consumer can read", served)
			}
		})
	}
}

func TestAggregateQoS_EmptyList(t *testing.T) {
	result := aggregateQoS(nil)
	if result.DnnMbrUplink != 0 || result.DnnMbrDownlink != 0 || result.BitrateUnit != "" || result.TrafficClass != nil {
		t.Fatalf("expected zero value for empty list, got %+v", result)
	}
}

func TestBuildSmProvisionedDataDocument(t *testing.T) {
	snssai := models.NewSnssai(1)
	snssai.SetSd("010203")
	dnnMap := map[string][]configmodels.DeviceGroupsIpDomainExpandedUeDnnQos{
		dnnInternet: {
			{
				DnnMbrUplink:   2000000,
				DnnMbrDownlink: 5000000,
				TrafficClass: &configmodels.TrafficClassInfo{
					Qci: 9,
				},
			},
		},
	}

	doc, err := buildSmProvisionedDataDocument(snssai, dnnMap, "208", "93", "208930100007487")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := doc[ueIdKey]; got != testSubscriberImsi {
		t.Fatalf("unexpected ueId: %v", got)
	}

	singleNssai, ok := doc["singlenssai"].(map[string]any)
	if !ok {
		t.Fatalf("singlenssai has unexpected type: %T", doc["singlenssai"])
	}
	if singleNssai["sd"] != "010203" {
		t.Fatalf("unexpected sd: %v", singleNssai["sd"])
	}

	dnnConfigurations, ok := doc["dnnconfigurations"].(map[string]any)
	if !ok {
		t.Fatalf("dnnconfigurations has unexpected type: %T", doc["dnnconfigurations"])
	}
	internet, ok := dnnConfigurations[dnnInternet].(map[string]any)
	if !ok {
		t.Fatalf("internet dnn config has unexpected type: %T", dnnConfigurations[dnnInternet])
	}

	qos, ok := internet["5gQosProfile"].(map[string]any)
	if !ok {
		t.Fatalf("5gQosProfile has unexpected type: %T", internet["5gQosProfile"])
	}
	arp, ok := qos["arp"].(map[string]any)
	if !ok {
		t.Fatalf("arp has unexpected type: %T", qos["arp"])
	}
	if arp["preemptCap"] != models.PREEMPTIONCAPABILITY_NOT_PREEMPT {
		t.Fatalf("unexpected preemptCap: %v", arp["preemptCap"])
	}
	if arp[priorityLevelKey] != int32(8) {
		t.Fatalf("unexpected arp priorityLevel: %v", arp[priorityLevelKey])
	}

	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("failed to marshal document: %v", err)
	}
	if strings.Contains(string(encoded), "{}") {
		t.Fatalf("document should not contain empty objects: %s", encoded)
	}
}

func TestUpdateSmProvisionedData_UsesPutOne(t *testing.T) {
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()

	mock := &NetworkSliceMockDBClient{}
	dbadapter.CommonDBClient = mock

	snssai := models.NewSnssai(1)
	snssai.SetSd("010203")
	dnnMap := map[string][]configmodels.DeviceGroupsIpDomainExpandedUeDnnQos{
		dnnInternet: {
			{
				DnnMbrUplink:   2000000,
				DnnMbrDownlink: 5000000,
				TrafficClass:   &configmodels.TrafficClassInfo{Qci: 9},
			},
		},
	}

	if err := updateSmProvisionedData(snssai, dnnMap, "208", "93", "208930100007487"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.postData) != 0 {
		t.Fatalf("expected no post calls, got %d", len(mock.postData))
	}
	if len(mock.putData) != 1 {
		t.Fatalf("expected one put call, got %d", len(mock.putData))
	}
	data, ok := mock.putData[0][dataKey].(map[string]any)
	if !ok {
		t.Fatalf("unexpected put payload type: %T", mock.putData[0][dataKey])
	}
	if _, ok = data["singlenssai"]; !ok {
		t.Fatal("expected singlenssai key in put payload")
	}
	if _, ok = data["dnnconfigurations"]; !ok {
		t.Fatal("expected dnnconfigurations key in put payload")
	}
}

func filteringRuleWithRates(unit string, mbrUl, mbrDl, gbrUl, gbrDl int32) configmodels.SliceApplicationFilteringRules {
	return configmodels.SliceApplicationFilteringRules{
		RuleName:       "rate-rule",
		BitrateUnit:    unit,
		AppMbrUplink:   mbrUl,
		AppMbrDownlink: mbrDl,
		AppGbrUplink:   gbrUl,
		AppGbrDownlink: gbrDl,
		TrafficClass:   &configmodels.TrafficClassInfo{Qci: 9, Arp: 1},
	}
}

// Guaranteed rates are configured in the rule's bitrate-unit, like the maximum rates, and must be
// normalised to bps on the same path. Left unconverted, a rule written in Mbps reaches the PCF a
// million times too small.
func TestNormalizeConvertsGuaranteedBitRatesToBps(t *testing.T) {
	slice := &configmodels.Slice{
		ApplicationFilteringRules: []configmodels.SliceApplicationFilteringRules{
			filteringRuleWithRates(bitrateUnitMbps, 50, 50, 10, 20),
		},
	}

	normalizeApplicationFilteringRules(slice)

	rule := slice.ApplicationFilteringRules[0]
	if rule.AppGbrUplink != 10_000_000 {
		t.Errorf("AppGbrUplink = %d, want 10000000 after normalising 10 Mbps", rule.AppGbrUplink)
	}
	if rule.AppGbrDownlink != 20_000_000 {
		t.Errorf("AppGbrDownlink = %d, want 20000000 after normalising 20 Mbps", rule.AppGbrDownlink)
	}
	if rule.AppMbrUplink != 50_000_000 {
		t.Errorf("AppMbrUplink = %d, want the maximum rates still normalised", rule.AppMbrUplink)
	}
}

// A negative rate must not become the largest storable one: an operator who configures -1 must not
// be served a 2.1 Gbps rate.
func TestConvertBitrateToInt32(t *testing.T) {
	testCases := []struct {
		name     string
		bitrate  int64
		expected int32
	}{
		{"unset", 0, 0},
		{"within the field", 10_000_000, 10_000_000},
		{"negative is not a rate", -1, 0},
		{"beyond the field is capped", math.MaxInt32 + 1, math.MaxInt32},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := convertBitrateToInt32(tc.bitrate); got != tc.expected {
				t.Errorf("convertBitrateToInt32(%d) = %d, want %d", tc.bitrate, got, tc.expected)
			}
		})
	}
}

// A rate that is negative, or too large for the field it is stored in, cannot be served as
// configured, so the slice is rejected rather than accepted with a different rate than was asked
// for.
func TestNetworkSlicePostHandler_BitrateValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	testCases := []struct {
		name          string
		rule          configmodels.SliceApplicationFilteringRules
		expectedCode  int
		expectedError string
	}{
		{
			name:          "negative maximum bit rate",
			rule:          filteringRuleWithRates(bitrateUnitMbps, -1, 10, 0, 0),
			expectedCode:  http.StatusBadRequest,
			expectedError: "invalid app-mbr-uplink",
		},
		{
			name:          "negative guaranteed bit rate",
			rule:          filteringRuleWithRates(bitrateUnitMbps, 10, 10, 0, -5),
			expectedCode:  http.StatusBadRequest,
			expectedError: "invalid app-gbr-downlink",
		},
		{
			name:          "guaranteed bit rate too large to store",
			rule:          filteringRuleWithRates(bitrateUnitGbps, 2, 2, 3, 0),
			expectedCode:  http.StatusBadRequest,
			expectedError: "invalid app-gbr-uplink",
		},
		{
			name:         "rates that fit are accepted",
			rule:         filteringRuleWithRates(bitrateUnitGbps, 2, 2, 1, 1),
			expectedCode: http.StatusOK,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			// Installed for every case, not only the accepted one: without it a rejected rate that
			// slipped through would fail this test with a 500 from the nil client rather than the
			// 200 that is the defect.
			dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}
			slice := networkSlice(testSliceName)
			slice.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{tc.rule}
			jsonBody, err := json.Marshal(slice)
			if err != nil {
				t.Fatalf("failed to marshal network slice %v", err)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)
			if tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`", tc.expectedCode, w.Code)
			}
			if tc.expectedError != "" && !strings.Contains(w.Body.String(), tc.expectedError) {
				t.Errorf("expected body to contain error about `%v`, got `%v`", tc.expectedError, w.Body.String())
			}
		})
	}
}

func ptr[T any](v T) *T {
	return &v
}

func ruleWithChargingData(chg *configmodels.ChargingDataInfo) configmodels.SliceApplicationFilteringRules {
	rule := filteringRuleWithRates(bitrateUnitMbps, 10, 10, 0, 0)
	rule.ChargingData = chg
	return rule
}

// storedSliceRule is the first rule of the slice document the handler wrote, as stored.
func storedSliceRule(t *testing.T, mock *NetworkSliceMockDBClient) map[string]any {
	t.Helper()
	for _, post := range mock.postData {
		if post[collKey] != sliceDataColl {
			continue
		}
		rules, ok := post[dataKey].(map[string]any)["application-filtering-rules"].([]any)
		if !ok || len(rules) == 0 {
			t.Fatalf("the stored slice has no rules: %v", post[dataKey])
		}
		return rules[0].(map[string]any)
	}
	t.Fatal("no slice was stored")
	return nil
}

// A rule's charging data reaches the PCF as the charging data of its PCC rule, which must carry a
// rating group and must not set online and offline to the same value (TS 29.512 Table 5.6.2.11-1,
// NOTE 1). A slice with charging data that cannot be served as configured is refused, and nothing
// is stored.
func TestNetworkSlicePostHandler_ChargingDataValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	testCases := []struct {
		name          string
		chg           *configmodels.ChargingDataInfo
		expectedError string
	}{
		{
			name:          "online set and no rating group",
			chg:           &configmodels.ChargingDataInfo{Online: ptr(true)},
			expectedError: "invalid charging-data rating-group 0",
		},
		{
			name:          "negative rating group",
			chg:           &configmodels.ChargingDataInfo{RatingGroup: -1},
			expectedError: "invalid charging-data rating-group -1",
		},
		{
			name:          "online and offline both true",
			chg:           &configmodels.ChargingDataInfo{RatingGroup: 10, Online: ptr(true), Offline: ptr(true)},
			expectedError: "online and offline are both true",
		},
		{
			name:          "online and offline both false",
			chg:           &configmodels.ChargingDataInfo{RatingGroup: 10, Online: ptr(false), Offline: ptr(false)},
			expectedError: "online and offline are both false",
		},
		{
			name:          "negative service identifier",
			chg:           &configmodels.ChargingDataInfo{RatingGroup: 10, ServiceId: -1},
			expectedError: "invalid charging-data service-id -1",
		},
		{
			name:          "unknown metering method",
			chg:           &configmodels.ChargingDataInfo{RatingGroup: 10, MeteringMethod: "BYTES"},
			expectedError: `invalid charging-data metering-method \"BYTES\"`, // quoted in a JSON body
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			mock := &NetworkSliceMockDBClient{}
			dbadapter.CommonDBClient = mock

			w := postSliceWithRule(t, router, ruleWithChargingData(tc.chg))

			if w.Code != http.StatusBadRequest {
				t.Errorf("expected `%v`, got `%v`", http.StatusBadRequest, w.Code)
			}
			if !strings.Contains(w.Body.String(), tc.expectedError) {
				t.Errorf("expected body to contain error about `%v`, got `%v`", tc.expectedError, w.Body.String())
			}
			if len(mock.postData) != 0 || len(mock.putData) != 0 {
				t.Errorf("a refused slice wrote to the database: posts %v, puts %v", mock.postData, mock.putData)
			}
		})
	}
}

// storedRatingGroupKey is the rating group's key in a stored rule's charging data.
const storedRatingGroupKey = "rating-group"

// Charging data that can be served is stored as posted, and a flag left unset is stored unset,
// not false: stored as false, neither flag set would become both false, which NOTE 1 forbids.
func TestNetworkSlicePostHandler_StoresChargingDataAsPosted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	testCases := []struct {
		name       string
		chg        configmodels.ChargingDataInfo
		storedKeys []string
	}{
		{
			name:       "rating group alone",
			chg:        configmodels.ChargingDataInfo{RatingGroup: 10},
			storedKeys: []string{storedRatingGroupKey},
		},
		{
			name:       "online alone",
			chg:        configmodels.ChargingDataInfo{RatingGroup: 10, Online: ptr(true)},
			storedKeys: []string{"online", storedRatingGroupKey},
		},
		{
			name: "every attribute",
			chg: configmodels.ChargingDataInfo{
				RatingGroup: 10, ServiceId: 7, Online: ptr(false), Offline: ptr(true), MeteringMethod: "VOLUME",
			},
			storedKeys: []string{"metering-method", "offline", "online", storedRatingGroupKey, "service-id"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			mock := &NetworkSliceMockDBClient{}
			dbadapter.CommonDBClient = mock

			w := postSliceWithRule(t, router, ruleWithChargingData(&tc.chg))
			if w.Code != http.StatusOK {
				t.Fatalf("expected `%v`, got `%v`: %s", http.StatusOK, w.Code, w.Body.String())
			}

			stored, ok := storedSliceRule(t, mock)["charging-data"].(map[string]any)
			if !ok {
				t.Fatal("the stored rule has no charging data")
			}
			if keys := slices.Sorted(maps.Keys(stored)); !slices.Equal(keys, tc.storedKeys) {
				t.Errorf("stored charging data %v has keys %v, want %v", stored, keys, tc.storedKeys)
			}
			var got configmodels.ChargingDataInfo
			raw, err := json.Marshal(stored)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.chg) {
				t.Errorf("stored charging data %+v, posted %+v", got, tc.chg)
			}
		})
	}
}

func postSliceWithRule(t *testing.T, router *gin.Engine, rule configmodels.SliceApplicationFilteringRules) *httptest.ResponseRecorder {
	t.Helper()
	slice := networkSlice(testSliceName)
	slice.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{rule}
	jsonBody, err := json.Marshal(slice)
	if err != nil {
		t.Fatalf("failed to marshal network slice %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func filteringRuleWithPorts(protocol, start, end int32) configmodels.SliceApplicationFilteringRules {
	return configmodels.SliceApplicationFilteringRules{
		RuleName:     "port-rule",
		Endpoint:     "10.0.0.0/8",
		Protocol:     protocol,
		StartPort:    start,
		EndPort:      end,
		TrafficClass: &configmodels.TrafficClassInfo{Qci: 9, Arp: 1},
	}
}

// The UPF refuses a port range it cannot install, and with it every session the rule applies to.
func TestNetworkSlicePostHandler_PortRangeValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	testCases := []struct {
		name          string
		rule          configmodels.SliceApplicationFilteringRules
		expectedCode  int
		expectedError string
	}{
		{"range of 101 ports", filteringRuleWithPorts(protocolUDP, 1000, 1100), http.StatusBadRequest, "covers more than 100 ports"},
		{"every port but zero", filteringRuleWithPorts(protocolTCP, 1, 65535), http.StatusBadRequest, "covers more than 100 ports"},
		{"start above end", filteringRuleWithPorts(protocolTCP, 81, 80), http.StatusBadRequest, "invalid port range 81-80"},
		{"start without end", filteringRuleWithPorts(protocolTCP, 80, 0), http.StatusBadRequest, "invalid port range 80-0"},
		{"negative start", filteringRuleWithPorts(protocolTCP, -1, 80), http.StatusBadRequest, "invalid port range -1-80"},
		{"end above the largest port", filteringRuleWithPorts(protocolUDP, 65500, 65536), http.StatusBadRequest, "invalid port range 65500-65536"},
		{"range of 100 ports", filteringRuleWithPorts(protocolUDP, 1000, 1099), http.StatusOK, ""},
		{"range from port zero", filteringRuleWithPorts(protocolUDP, 0, 99), http.StatusOK, ""},
		{"single port", filteringRuleWithPorts(protocolTCP, 443, 443), http.StatusOK, ""},
		{"no port", filteringRuleWithPorts(protocolTCP, 0, 0), http.StatusOK, ""},
		{"every port", filteringRuleWithPorts(protocolTCP, 0, 65535), http.StatusOK, ""},
		// No SDF filter carries ports for any other protocol, so they never reach the UPF.
		{"ports on a rule for any protocol", filteringRuleWithPorts(0, 1, 65535), http.StatusOK, ""},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			// Installed for every case, so that a range that slipped through answers 200, not a 500
			// from the nil client.
			dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}
			slice := networkSlice(testSliceName)
			slice.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{tc.rule}
			jsonBody, err := json.Marshal(slice)
			if err != nil {
				t.Fatalf("failed to marshal network slice %v", err)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)
			if tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`: %s", tc.expectedCode, w.Code, w.Body.String())
			}
			if tc.expectedError != "" && !strings.Contains(w.Body.String(), tc.expectedError) {
				t.Errorf("expected body to contain error about `%v`, got `%v`", tc.expectedError, w.Body.String())
			}
		})
	}
}

func sliceOnUpf(name, upf string, rules ...configmodels.SliceApplicationFilteringRules) configmodels.Slice {
	slice := networkSlice(name)
	slice.SliceName = name
	slice.SiteInfo.Upf = map[string]any{"upf-name": upf}
	slice.ApplicationFilteringRules = rules
	return slice
}

func ruleTo(endpoint string, protocol, start, end int32) configmodels.SliceApplicationFilteringRules {
	rule := filteringRuleWithPorts(protocol, start, end)
	rule.Endpoint = endpoint
	return rule
}

// Seven shapes besides any traffic, one per prefix length.
func sevenPrefixRules() []configmodels.SliceApplicationFilteringRules {
	return []configmodels.SliceApplicationFilteringRules{
		ruleTo("10.0.0.0/8", 0, 0, 0),
		ruleTo("172.16.0.0/12", 0, 0, 0),
		ruleTo("192.168.0.0/16", 0, 0, 0),
		ruleTo("100.64.0.0/20", 0, 0, 0),
		ruleTo("192.0.2.0/24", 0, 0, 0),
		ruleTo("198.51.100.0/28", 0, 0, 0),
		ruleTo("203.0.113.9", 0, 0, 0),
	}
}

// The UPF's table is shared by every slice it serves, so the shapes are counted across them.
func TestValidateUpfRuleShapes(t *testing.T) {
	// canonicalFlow reads the spec-compliant-SDF flag to place a rule's ports as the UPF receives
	// them; pin it so the shapes do not depend on whatever a prior test left in the global config.
	origConfig := factory.WebUIConfig
	defer func() { factory.WebUIConfig = origConfig }()
	factory.WebUIConfig = &factory.Config{Configuration: &factory.Configuration{}}

	allowAll := ruleTo("0.0.0.0/0", 0, 0, 0)
	testCases := []struct {
		name         string
		stored       []configmodels.Slice
		posted       configmodels.Slice
		expectedCode int
	}{
		{
			name:         "eight shapes in one slice",
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll)...),
			expectedCode: http.StatusOK,
		},
		{
			name:         "nine shapes in one slice",
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll, ruleTo("0.0.0.0/0", protocolTCP, 0, 0))...),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "nine shapes across two slices on the same UPF",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", sevenPrefixRules()...)},
			posted:       sliceOnUpf("a", "upf1", allowAll, ruleTo("10.0.0.0/8", protocolUDP, 5060, 5060)),
			expectedCode: http.StatusBadRequest,
		},
		{
			// It is given a default rule permitting any traffic, which is a shape of its own.
			name:         "a slice without rules on a UPF already holding eight other shapes",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", append(sevenPrefixRules(), ruleTo("0.0.0.0/0", protocolTCP, 0, 0))...)},
			posted:       sliceOnUpf("a", "upf1"),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "the same slices on different UPFs",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf2", sevenPrefixRules()...)},
			posted:       sliceOnUpf("a", "upf1", allowAll, ruleTo("10.0.0.0/8", protocolUDP, 5060, 5060)),
			expectedCode: http.StatusOK,
		},
		{
			// The stored version is the one being replaced, so its shapes do not count.
			name:         "replacing a slice's own rules",
			stored:       []configmodels.Slice{sliceOnUpf("a", "upf1", sevenPrefixRules()...)},
			posted:       sliceOnUpf("a", "upf1", allowAll, ruleTo("10.0.0.0/8", protocolUDP, 5060, 5060)),
			expectedCode: http.StatusOK,
		},
		{
			// The address, TCP or UDP, a single port or a range, and the full range as any port:
			// none of them changes a mask. Twelve rules, eight shapes.
			name: "rules that differ only in what does not change a mask",
			posted: sliceOnUpf("a", "upf1", append(sevenPrefixRules()[:5],
				allowAll,
				ruleTo("198.18.0.0/24", 0, 0, 0),
				ruleTo("11.0.0.0/8", 0, 0, 0),
				ruleTo("0.0.0.0/0", protocolTCP, 443, 443),
				ruleTo("0.0.0.0/0", protocolUDP, 5060, 5070),
				ruleTo("0.0.0.0/0", protocolTCP, 0, 0),
				ruleTo("0.0.0.0/0", protocolUDP, 0, 65535),
			)...),
			expectedCode: http.StatusOK,
		},
		{
			// The full range is any port, so it shares the shape of a rule with no port. Nine
			// shapes only if it does.
			name: "nine shapes, one of them written as the full port range",
			posted: sliceOnUpf("a", "upf1", append(sevenPrefixRules()[:6],
				allowAll,
				ruleTo("0.0.0.0/0", protocolTCP, 443, 443),
				ruleTo("0.0.0.0/0", protocolUDP, 0, 65535),
			)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// The UPF drops a filter it cannot parse and matches all of the UE's traffic instead.
			name: "an endpoint the UPF cannot parse has the shape of any traffic",
			posted: sliceOnUpf("a", "upf1", append(sevenPrefixRules(),
				ruleTo("0.0.0.0/0", protocolTCP, 0, 0),
				ruleTo("not-an-address", protocolTCP, 80, 80),
			)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			name: "an endpoint the UPF cannot parse shares the shape of any traffic",
			posted: sliceOnUpf("a", "upf1", append(sevenPrefixRules(),
				allowAll,
				ruleTo("not-an-address", protocolTCP, 80, 80),
			)...),
			expectedCode: http.StatusOK,
		},
		{
			name:         "a stored port range the UPF cannot parse shares the shape of any traffic",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo("10.0.0.0/8", protocolTCP, 81, 80))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll)...),
			expectedCode: http.StatusOK,
		},
		{
			// The UPF refuses a range it cannot install before writing anything, so it takes no mask.
			name:         "a stored port range too wide to install takes no shape",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo("10.0.0.0/8", protocolTCP, 1000, 1100))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules()[:6], ruleTo("0.0.0.0/0", protocolTCP, 0, 0), ruleTo("0.0.0.0/0", protocolUDP, 53, 53))...),
			expectedCode: http.StatusOK,
		},
		{
			// The UPF keeps the low 32 bits of an IPv6 mask: a /64 and a /32 match any address, a
			// /120 is a /24, and a bare host and a /128 are a /32. Eight shapes.
			name: "an IPv6 endpoint has the shape of its low 32 bits",
			posted: sliceOnUpf("a", "upf1", append(sevenPrefixRules(),
				allowAll,
				ruleTo("2001:db8::/64", 0, 0, 0),
				ruleTo("2001:db8::/32", 0, 0, 0),
				ruleTo("2001:db8::1", 0, 0, 0),
				ruleTo("2001:db8::/120", 0, 0, 0),
				ruleTo("2001:db8::/128", 0, 0, 0),
			)...),
			expectedCode: http.StatusOK,
		},
		{
			// A bare IPv6 host is a full address, so it reaches the datapath as the low 32 bits of a
			// /128 -- a /32 there -- not as the match-any a 32-bit prefix would give. The eight rules
			// before it hold a match-any (0.0.0.0/0) but no /32, so a bare host read as match-any
			// would fold into the eighth and fit; read as a /32 it is the ninth and does not.
			name: "a bare IPv6 host counts as a /32, not as any address",
			posted: sliceOnUpf("a", "upf1",
				ruleTo("10.0.0.0/8", 0, 0, 0),
				ruleTo("172.16.0.0/12", 0, 0, 0),
				ruleTo("192.168.0.0/16", 0, 0, 0),
				ruleTo("100.64.0.0/20", 0, 0, 0),
				ruleTo("192.0.2.0/24", 0, 0, 0),
				ruleTo("198.51.100.0/28", 0, 0, 0),
				ruleTo("203.0.113.0/30", 0, 0, 0),
				allowAll,
				ruleTo("2001:db8::1", 0, 0, 0),
			),
			expectedCode: http.StatusBadRequest,
		},
		{
			// An IPv4-mapped IPv6 literal is written with colons, so the UPF reads it as a full
			// 128-bit host just like any other IPv6 address, reaching the datapath as a /32 -- not
			// as the match-any a 32-bit prefix would give, which is what its IPv4 form (To4) would
			// wrongly suggest. The eight rules before it hold a match-any (0.0.0.0/0) but no /32, so
			// a mapped host read as match-any would fold into the eighth and fit; read as a /32 it
			// is the ninth and does not.
			name: "an IPv4-mapped IPv6 host counts as a /32, not as any address",
			posted: sliceOnUpf("a", "upf1",
				ruleTo("10.0.0.0/8", 0, 0, 0),
				ruleTo("172.16.0.0/12", 0, 0, 0),
				ruleTo("192.168.0.0/16", 0, 0, 0),
				ruleTo("100.64.0.0/20", 0, 0, 0),
				ruleTo("192.0.2.0/24", 0, 0, 0),
				ruleTo("198.51.100.0/28", 0, 0, 0),
				ruleTo("203.0.113.0/30", 0, 0, 0),
				allowAll,
				ruleTo("::ffff:192.0.2.1", 0, 0, 0),
			),
			expectedCode: http.StatusBadRequest,
		},
		{
			name: "an IPv6 /120 counts as a /24",
			posted: sliceOnUpf("a", "upf1",
				ruleTo("10.0.0.0/8", 0, 0, 0),
				ruleTo("172.16.0.0/12", 0, 0, 0),
				ruleTo("192.168.0.0/16", 0, 0, 0),
				ruleTo("100.64.0.0/20", 0, 0, 0),
				ruleTo("198.51.100.0/28", 0, 0, 0),
				ruleTo("203.0.113.9", 0, 0, 0),
				allowAll,
				ruleTo("0.0.0.0/0", protocolTCP, 0, 0),
				ruleTo("2001:db8::/120", 0, 0, 0),
			),
			expectedCode: http.StatusBadRequest,
		},
		{
			// A stored endpoint of several fields may parse at the UPF into any shape, so each
			// counts as one of its own. Nine shapes.
			name:         "a stored endpoint of several fields counts as a shape of its own",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo("10.0.0.0/8 80", 0, 0, 0))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// The same text parses differently with a different protocol and ports. Nine shapes.
			name: "a stored endpoint of several fields counts once per protocol and port",
			stored: []configmodels.Slice{sliceOnUpf("b", "upf1",
				ruleTo("10.0.0.0/8 80", protocolTCP, 80, 80),
				ruleTo("10.0.0.0/8 80", protocolUDP, 0, 0),
			)},
			posted:       sliceOnUpf("a", "upf1", sevenPrefixRules()...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// "any" is any address, but its protocol and ports still set the mask. Nine shapes.
			name: "an any endpoint counts by its protocol and port",
			posted: sliceOnUpf("a", "upf1", append(sevenPrefixRules(),
				ruleTo("any", protocolTCP, 80, 80),
				ruleTo("any", protocolUDP, 0, 0),
			)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// BuildSDFFilter writes it as given, not as "any", so it is a prefix length of its own.
			// Nine shapes.
			name:         "a narrower prefix of 0.0.0.0 has a shape of its own",
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll, ruleTo("0.0.0.0/1", 0, 0, 0))...),
			expectedCode: http.StatusBadRequest,
		},
		{
			name: "an any endpoint shares the shape of 0.0.0.0/0",
			posted: sliceOnUpf("a", "upf1", append(sevenPrefixRules(),
				ruleTo("any", protocolTCP, 80, 80),
				ruleTo("0.0.0.0/0", protocolUDP, 53, 53),
			)...),
			expectedCode: http.StatusOK,
		},
		{
			// Where the ports are written before "to assigned", a stored endpoint of several
			// fields moves them out of place, so a range that would be refused may still parse
			// into a shape. Counted conservatively. Nine shapes.
			name:         "a stored endpoint of several fields counts even with a range too wide to install",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo("10.0.0.0/8 80", protocolTCP, 1024, 65535))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "a stored endpoint of several fields counts even with a range the UPF cannot parse",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo("10.0.0.0/8 80", protocolTCP, 100, 50))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// Both mean any port for an endpoint of one field, but only 0-0 leaves the ports out of
			// the filter, and around an endpoint of several fields that can change what parses.
			name: "a stored endpoint of several fields counts once per filter it writes",
			stored: []configmodels.Slice{sliceOnUpf("b", "upf1",
				ruleTo("10.0.0.0/8 to assigned", protocolTCP, 0, 0),
				ruleTo("10.0.0.0/8 to assigned", protocolTCP, 0, 65535),
			)},
			posted:       sliceOnUpf("a", "upf1", sevenPrefixRules()...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// One component of the filter differs in each. Nine shapes.
			name: "a stored endpoint of several fields counts once per protocol and per start and end port",
			stored: []configmodels.Slice{sliceOnUpf("b", "upf1",
				ruleTo("10.0.0.0/8 80", protocolTCP, 80, 80),
				ruleTo("10.0.0.0/8 80", protocolUDP, 80, 80),
				ruleTo("10.0.0.0/8 80", protocolTCP, 70, 80),
				ruleTo("10.0.0.0/8 80", protocolTCP, 80, 90),
			)},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules()[:4], allowAll)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			name: "stored rules writing the same filter share a shape",
			stored: []configmodels.Slice{sliceOnUpf("b", "upf1",
				ruleTo("10.0.0.0/8 80", protocolTCP, 80, 80),
				ruleTo("10.0.0.0/8 80", protocolTCP, 80, 80),
			)},
			posted:       sliceOnUpf("a", "upf1", sevenPrefixRules()...),
			expectedCode: http.StatusOK,
		},
		{
			// The UPF splits the filter on whitespace, so a stored endpoint padded with it is still
			// one field. Nine shapes.
			name:         "a stored endpoint padded with whitespace counts by its prefix",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo(" 192.0.2.0/30 ", 0, 0, 0))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "a stored any padded with whitespace counts by its protocol and port",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo(" any ", protocolTCP, 80, 80))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules(), allowAll)...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// BuildSDFFilter writes only an endpoint beginning 0.0.0.0 as "any"; with a
			// space before it, the UPF reads the prefix as written. Nine shapes.
			name:         "a stored 0.0.0.0 prefix after whitespace counts by its prefix",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", ruleTo(" 0.0.0.0/8", 0, 0, 0))},
			posted:       sliceOnUpf("a", "upf1", append(sevenPrefixRules()[1:], allowAll, ruleTo("0.0.0.0/0", protocolTCP, 0, 0))...),
			expectedCode: http.StatusBadRequest,
		},
		{
			// Neither carries its ports or protocol into the filter: both write "ip". Eight shapes.
			name: "stored endpoints of several fields on rules for any protocol share the filter they write",
			stored: []configmodels.Slice{sliceOnUpf("b", "upf1",
				ruleTo("10.0.0.0/8 80", 1, 0, 0),
				ruleTo("10.0.0.0/8 80", 0, 5, 9),
			)},
			posted:       sliceOnUpf("a", "upf1", sevenPrefixRules()...),
			expectedCode: http.StatusOK,
		},
		{
			name:         "a slice naming no UPF is not counted",
			stored:       []configmodels.Slice{sliceOnUpf("b", "upf1", sevenPrefixRules()...)},
			posted:       sliceOnUpf("a", "", append(sevenPrefixRules(), allowAll, ruleTo("0.0.0.0/0", protocolTCP, 0, 0))...),
			expectedCode: http.StatusOK,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			dbadapter.CommonDBClient = &NetworkSliceMockDBClient{slices: tc.stored}

			code, err := validateUpfRuleShapes(tc.posted, tc.posted.SliceName)
			if code != tc.expectedCode {
				t.Errorf("expected `%v`, got `%v` (%v)", tc.expectedCode, code, err)
			}
			if (err != nil) != (tc.expectedCode != http.StatusOK) {
				t.Errorf("unexpected error %v for status %v", err, code)
			}
		})
	}
}

// Only a prefix of length 0, or a legacy endpoint beginning 0.0.0.0 that is not a prefix, is
// widened to "any"; a narrower prefix of 0.0.0.0 reaches the filter as given.
func TestBuildSDFFilterWritesOnlyAZeroPrefixAsAny(t *testing.T) {
	origConfig := factory.WebUIConfig
	defer func() { factory.WebUIConfig = origConfig }()
	factory.WebUIConfig = &factory.Config{Configuration: &factory.Configuration{}}

	const fromAny = "permit out ip from any to assigned"
	testCases := []struct {
		endpoint string
		want     string
	}{
		{"0.0.0.0/0", fromAny},
		{"0.0.0.0", fromAny},
		{"0.0.0.0/0 80", fromAny},
		{"0.0.0.0/1 80", fromAny},
		{"0.0.0.0/1", "permit out ip from 0.0.0.0/1 to assigned"},
		{"0.0.0.0/30", "permit out ip from 0.0.0.0/30 to assigned"},
		{"0.0.0.0/32", "permit out ip from 0.0.0.0/32 to assigned"},
		{"198.18.0.0/15", "permit out ip from 198.18.0.0/15 to assigned"},
		{"any", fromAny},
	}
	for _, tc := range testCases {
		if got := BuildSDFFilter(ruleTo(tc.endpoint, 0, 0, 0)); got != tc.want {
			t.Errorf("endpoint %q: got %q, want %q", tc.endpoint, got, tc.want)
		}
	}
}

// upf-rule-shape-limit replaces the default of eight; 0 keeps it.
func TestValidateUpfRuleShapesReadsTheConfiguredLimit(t *testing.T) {
	origConfig := factory.WebUIConfig
	defer func() { factory.WebUIConfig = origConfig }()
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}

	nineShapes := sliceOnUpf("a", "upf1", append(sevenPrefixRules(), ruleTo("0.0.0.0/0", 0, 0, 0), ruleTo("0.0.0.0/0", protocolTCP, 0, 0))...)
	testCases := []struct {
		limit        int
		expectedCode int
	}{
		{0, http.StatusBadRequest},
		{8, http.StatusBadRequest},
		{9, http.StatusOK},
		{factory.MaxUpfRuleShapeLimit, http.StatusOK},
	}
	for _, tc := range testCases {
		t.Run(fmt.Sprintf("limit %d", tc.limit), func(t *testing.T) {
			factory.WebUIConfig = &factory.Config{Configuration: &factory.Configuration{UpfRuleShapeLimit: tc.limit}}
			code, err := validateUpfRuleShapes(nineShapes, nineShapes.SliceName)
			if code != tc.expectedCode {
				t.Errorf("expected `%v`, got `%v` (%v)", tc.expectedCode, code, err)
			}
		})
	}
}

// A stored endpoint of several fields shares a modelled rule's shape when it writes the same SDF
// filter: the UPF installs one mask for the two, so counting them apart would reject a slice that
// fits. With spec-compliant-SDF the ports sit right after the endpoint, so a legacy
// "10.0.0.0/8 80-80" carrying no ports of its own writes exactly what a clean "10.0.0.0/8" with
// ports 80-80 does. Without it the ports sit after "to assigned", so the two filters differ and the
// rules do count apart.
func TestValidateUpfRuleShapesFoldsLegacyEndpointWritingTheSameFilter(t *testing.T) {
	origConfig := factory.WebUIConfig
	defer func() { factory.WebUIConfig = origConfig }()

	modeled := ruleTo("10.0.0.0/8", protocolTCP, 80, 80)
	legacy := ruleTo("10.0.0.0/8 80-80", protocolTCP, 0, 0)
	// Seven prefix shapes, then an eighth from the modelled rule's port; the legacy rule is the one
	// that either folds into the eighth or becomes a ninth.
	posted := sliceOnUpf("a", "upf1", append(sevenPrefixRules(), modeled, legacy)...)

	testCases := []struct {
		name          string
		specCompliant bool
		expectedCode  int
	}{
		{"spec-compliant SDF writes the same filter for both", true, http.StatusOK},
		{"legacy SDF writes a different filter for each", false, http.StatusBadRequest},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			factory.WebUIConfig = &factory.Config{Configuration: &factory.Configuration{SdfComp: tc.specCompliant}}
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}

			code, err := validateUpfRuleShapes(posted, posted.SliceName)
			if code != tc.expectedCode {
				t.Errorf("expected `%v`, got `%v` (%v)", tc.expectedCode, code, err)
			}
			if (err != nil) != (tc.expectedCode != http.StatusOK) {
				t.Errorf("unexpected error %v for status %v", err, code)
			}
		})
	}
}

// A modelable rule the UPF refuses before installing anything -- a port range too wide -- takes no
// mask, and a legacy endpoint writing the same filter is refused the same way, so it must take no
// shape either. With spec-compliant-SDF the ports sit right after the endpoint, so a legacy
// "10.0.0.0/8 1000-1100" carrying no ports of its own writes exactly what a clean "10.0.0.0/8" with
// the oversized range 1000-1100 does; the legacy copy folds into the refused rule and adds nothing.
// Without it the filters differ, so the legacy copy still counts as a shape of its own.
func TestValidateUpfRuleShapesFoldsLegacyEndpointOntoARefusedFilter(t *testing.T) {
	origConfig := factory.WebUIConfig
	defer func() { factory.WebUIConfig = origConfig }()

	// The range is wider than maxRulePortRangeWidth, so the UPF refuses the rule before installing a
	// mask and it takes no shape of its own.
	refused := ruleTo("10.0.0.0/8", protocolTCP, 1000, 1100)
	legacy := ruleTo("10.0.0.0/8 1000-1100", protocolTCP, 0, 0)
	// Seven prefix shapes and any traffic make eight; the legacy rule either folds onto the refused
	// filter and adds nothing or becomes a ninth.
	posted := sliceOnUpf("a", "upf1", append(sevenPrefixRules(), ruleTo("0.0.0.0/0", 0, 0, 0), refused, legacy)...)

	testCases := []struct {
		name          string
		specCompliant bool
		expectedCode  int
	}{
		{"spec-compliant SDF writes the refused filter for both", true, http.StatusOK},
		{"legacy SDF writes a different filter for each", false, http.StatusBadRequest},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			factory.WebUIConfig = &factory.Config{Configuration: &factory.Configuration{SdfComp: tc.specCompliant}}
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}

			code, err := validateUpfRuleShapes(posted, posted.SliceName)
			if code != tc.expectedCode {
				t.Errorf("expected `%v`, got `%v` (%v)", tc.expectedCode, code, err)
			}
			if (err != nil) != (tc.expectedCode != http.StatusOK) {
				t.Errorf("unexpected error %v for status %v", err, code)
			}
		})
	}
}

// The count needs every slice on the UPF; without them it cannot say the slice fits.
func TestValidateUpfRuleShapesReportsAFailedLookup(t *testing.T) {
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{err: errors.New("db unavailable")}

	code, err := validateUpfRuleShapes(sliceOnUpf("a", "upf1"), "a")
	if code != http.StatusInternalServerError || err == nil {
		t.Errorf("expected `%v` and an error, got `%v` (%v)", http.StatusInternalServerError, code, err)
	}
}

func TestNetworkSlicePostHandler_RefusesTooManyRuleShapes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()
	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}

	slice := networkSlice(testSliceName)
	slice.ApplicationFilteringRules = append(sevenPrefixRules(), ruleTo("0.0.0.0/0", 0, 0, 0), ruleTo("0.0.0.0/0", protocolTCP, 0, 0))
	jsonBody, err := json.Marshal(slice)
	if err != nil {
		t.Fatalf("failed to marshal network slice %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected `%v`, got `%v`: %s", http.StatusBadRequest, w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "9 distinct shapes") {
		t.Errorf("expected body to name the shape count, got `%v`", w.Body.String())
	}
}

// The endpoint is written into the SDF filter as it is, so only a single address, prefix or "any"
// reaches the UPF as one.
func TestNetworkSlicePostHandler_EndpointValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	testCases := []struct {
		endpoint     string
		expectedCode int
	}{
		{"10.0.0.0/8 80", http.StatusBadRequest},
		{"10.0.0.0/8 to assigned", http.StatusBadRequest},
		{"not-an-address", http.StatusBadRequest},
		{"10.0.0.0/33", http.StatusBadRequest},
		{"10.0.0.1", http.StatusOK},
		{"10.0.0.0/8", http.StatusOK},
		{"0.0.0.0/0", http.StatusOK},
		{"any", http.StatusOK},
		{"2001:db8::/64", http.StatusOK},
		{"", http.StatusOK},
	}

	for _, tc := range testCases {
		t.Run(tc.endpoint, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}
			slice := networkSlice(testSliceName)
			slice.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{ruleTo(tc.endpoint, protocolTCP, 80, 80)}
			jsonBody, err := json.Marshal(slice)
			if err != nil {
				t.Fatalf("failed to marshal network slice %v", err)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)
			if tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`: %s", tc.expectedCode, w.Code, w.Body.String())
			}
			if tc.expectedCode != http.StatusOK && !strings.Contains(w.Body.String(), "invalid endpoint") {
				t.Errorf("expected body to name the endpoint, got `%v`", w.Body.String())
			}
		})
	}
}

// A rule stored before its values were refused is accepted again unchanged, so the slice it is in
// can still be edited by reading it, changing something else and posting it back; a changed or new
// rule is validated in full.
func TestNetworkSlicePostHandler_AcceptsAStoredRuleUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)

	// A port range wider than the UPF installs, refused since it was stored. Rules stored before
	// the unit was normalised keep the operator's unit; a GET labels them bps.
	legacy := func(unit string) configmodels.SliceApplicationFilteringRules {
		rule := ruleTo("10.0.0.0/8", protocolTCP, 1000, 2000)
		rule.BitrateUnit = unit
		rule.AppMbrUplink = 5000000
		rule.AppMbrDownlink = 5000000
		return rule
	}
	storedWith := func(rule configmodels.SliceApplicationFilteringRules) *NetworkSliceMockDBClient {
		stored := networkSlice(testSliceName)
		stored.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{rule}
		return &NetworkSliceMockDBClient{slices: []configmodels.Slice{stored}}
	}
	post := func(t *testing.T, slice configmodels.Slice) *httptest.ResponseRecorder {
		jsonBody, err := json.Marshal(slice)
		if err != nil {
			t.Fatalf("failed to marshal network slice %v", err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	// What a client posts back: the slice as a GET returns it, with its gNB changed.
	readBack := func(t *testing.T) configmodels.Slice {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/config/v1/network-slice/"+testSliceName, nil)
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET answered %v: %s", w.Code, w.Body.String())
		}
		var slice configmodels.Slice
		if err := json.Unmarshal(w.Body.Bytes(), &slice); err != nil {
			t.Fatalf("failed to decode the GET response: %v", err)
		}
		slice.SiteInfo.GNodeBs = []configmodels.SliceSiteInfoGNodeBs{{Name: "demo-gnb2", Tac: 2}}
		return slice
	}

	testCases := []struct {
		name         string
		db           *NetworkSliceMockDBClient
		edit         func(*configmodels.Slice)
		expectedCode int
	}{
		{"stored in Mbps, read back unchanged", storedWith(legacy(bitrateUnitMbps)), func(*configmodels.Slice) {}, http.StatusOK},
		{"stored without a unit, read back unchanged", storedWith(legacy("")), func(*configmodels.Slice) {}, http.StatusOK},
		{"stored in bps, read back unchanged", storedWith(legacy(bitrateUnitBps)), func(*configmodels.Slice) {}, http.StatusOK},
		{"the stored rule changed", storedWith(legacy(bitrateUnitMbps)), func(s *configmodels.Slice) {
			s.ApplicationFilteringRules[0].EndPort = 1500
		}, http.StatusBadRequest},
		{"the stored rule beside a new refused rule", storedWith(legacy(bitrateUnitMbps)), func(s *configmodels.Slice) {
			s.ApplicationFilteringRules = append(s.ApplicationFilteringRules, ruleTo("10.0.0.0/8 80", 0, 0, 0))
		}, http.StatusBadRequest},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			originalDBClient := dbadapter.CommonDBClient
			defer func() { dbadapter.CommonDBClient = originalDBClient }()
			dbadapter.CommonDBClient = tc.db
			slice := readBack(t)
			tc.edit(&slice)
			if w := post(t, slice); tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`: %s", tc.expectedCode, w.Code, w.Body.String())
			}
		})
	}

	t.Run("the same rule in a slice that is not stored", func(t *testing.T) {
		originalDBClient := dbadapter.CommonDBClient
		defer func() { dbadapter.CommonDBClient = originalDBClient }()
		dbadapter.CommonDBClient = &NetworkSliceMockDBClient{}
		slice := networkSlice(testSliceName)
		slice.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{legacy(bitrateUnitBps)}
		if w := post(t, slice); w.Code != http.StatusBadRequest {
			t.Errorf("expected `%v`, got `%v`: %s", http.StatusBadRequest, w.Code, w.Body.String())
		}
	})
	t.Run("the stored slice cannot be read", func(t *testing.T) {
		originalDBClient := dbadapter.CommonDBClient
		defer func() { dbadapter.CommonDBClient = originalDBClient }()
		dbadapter.CommonDBClient = &NetworkSliceMockDBClient{err: errors.New("db down")}
		slice := networkSlice(testSliceName)
		slice.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{legacy(bitrateUnitBps)}
		if w := post(t, slice); w.Code != http.StatusInternalServerError {
			t.Errorf("expected `%v`, got `%v`: %s", http.StatusInternalServerError, w.Code, w.Body.String())
		}
	})
}

// A GET returns the stored rule, so the unit has to describe the stored value. The property that
// matters is idempotence: posting back what a GET returned must not multiply the rates again.
func TestNormalizeRewritesTheUnitToTheStoredOne(t *testing.T) {
	slice := &configmodels.Slice{
		ApplicationFilteringRules: []configmodels.SliceApplicationFilteringRules{
			filteringRuleWithRates(bitrateUnitMbps, 50, 50, 10, 20),
		},
	}

	normalizeApplicationFilteringRules(slice)

	if got := slice.ApplicationFilteringRules[0].BitrateUnit; got != bitrateUnitBps {
		t.Errorf("BitrateUnit = %q, want %q once the rates are bps", got, bitrateUnitBps)
	}

	normalizeApplicationFilteringRules(slice)

	rule := slice.ApplicationFilteringRules[0]
	if rule.AppMbrUplink != 50_000_000 || rule.AppGbrUplink != 10_000_000 {
		t.Errorf("normalising the stored rule again changed it: MBR %d, GBR %d", rule.AppMbrUplink, rule.AppGbrUplink)
	}
}

// ConvertToString renders the rate served to the PCF, so what it drops is what the network does
// not deliver. Integer division chose the largest unit and truncated to it: 2147000000 bps was
// served as "2 Gbps", 147 Mbps below the rate configured, where "2147 Mbps" describes it exactly.
//
// The table has the shape it does because of what the next hop can read, not because of what is
// true. omec-project/smf's GetBitRate has no case for bps and defaults to Mbps, so an exact
// "1500 bps" would signal the UE 1500 Mbps; and it reads the numeral into a uint16, so an exact
// "65536 Mbps" reaches the UE as 0 and a truthful "2147000 Kbps" as 49848. Both halves of that --
// the unit and the size of the numeral -- are what the cases below pin.
func TestConvertToStringNamesTheLargestUnitThatIsExactAndReadable(t *testing.T) {
	tests := []struct {
		name string
		bps  uint64
		want string
	}{
		{"a whole number of Gbps", 2000000000, "2 Gbps"},
		{"a whole number of Mbps but not of Gbps", 2147000000, "2147 Mbps"},
		{"a whole number of Mbps", 10000000, "10 Mbps"},
		{"a whole number of Kbps", 20000, "20 Kbps"},
		{"not a whole number of Kbps, truncated rather than served in bps", 1500, "1 Kbps"},
		{"no unit is exact, so the smallest that fits the numeral", 2147000001, "2147 Mbps"},
		{"the largest numeral a consumer can hold", 65535000000, "65535 Mbps"},
		{"one Mbps past that numeral, so the unit above it", 65536000000, "65 Gbps"},
		{"a whole number of Kbps whose numeral does not fit", 65536000, "65 Mbps"},
		{"below a Kbps, which has no smaller unit to fall back to", 500, "500 bps"},
		{"past what a Gbps numeral holds, which only a device-group rate reaches", 9223372036854775807, "9223372036854775807 bps"},
		{"no rate", 0, "0 bps"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ConvertToString(tc.bps); got != tc.want {
				t.Errorf("ConvertToString(%d) = %q, want %q", tc.bps, got, tc.want)
			}
		})
	}
}

// A rule written before the ingest path started storing the unit holds bps rates under whatever
// unit the operator posted. The GET has to say bps, or the operator reads a rate labelled a
// thousand times its own value -- and posting that document back unchanged multiplies it again,
// which is the way a slice's rates drift without anyone editing them.
func TestGetNetworkSliceByNameLabelsStoredRatesAsBps(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	originalDBClient := dbadapter.CommonDBClient
	defer func() { dbadapter.CommonDBClient = originalDBClient }()

	// What a rule written before that contract looks like in the database: rates already in bps,
	// beside the unit the operator posted them in.
	// A kbps rule, not an Mbps one: 2000000 re-multiplied is 2000000000, which still fits the
	// stored field. The label is what stops it, and the assertion that catches the drift is the
	// comparison at the end rather than the status code -- an Mbps rule this size is refused by
	// the rate validation instead, which is a different failure and would hide this one.
	stored := networkSlice(testSliceName)
	stored.ApplicationFilteringRules = []configmodels.SliceApplicationFilteringRules{
		filteringRuleWithRates("kbps", 2000000, 1000000, 500000, 250000),
	}
	dbadapter.CommonDBClient = &NetworkSliceMockDBClient{slices: []configmodels.Slice{stored}}

	c.Params = append(c.Params, gin.Param{Key: sliceNameKey, Value: testSliceName})
	GetNetworkSliceByName(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected StatusCode %d, got %d", http.StatusOK, w.Code)
	}
	var returned configmodels.Slice
	if err := json.Unmarshal(w.Body.Bytes(), &returned); err != nil {
		t.Fatalf("failed to unmarshal the returned slice: %v", err)
	}
	if len(returned.ApplicationFilteringRules) != 1 {
		t.Fatalf("expected 1 filtering rule, got %d", len(returned.ApplicationFilteringRules))
	}
	rule := returned.ApplicationFilteringRules[0]
	if rule.BitrateUnit != bitrateUnitBps {
		t.Errorf("bitrate-unit = %q, want %q: the stored rates are bps", rule.BitrateUnit, bitrateUnitBps)
	}
	if rule.AppMbrUplink != 2000000 || rule.AppGbrUplink != 500000 {
		t.Errorf("the returned rates were altered: mbr-ul = %d, gbr-ul = %d", rule.AppMbrUplink, rule.AppGbrUplink)
	}

	// The property the label exists for, driven through the write path the operator's tool uses
	// rather than through the normalizer alone: validation reads the unit before anything is
	// converted, so a test that called normalize directly would keep passing if that order
	// changed.
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	AddConfigV1Service(router)
	postMock := &NetworkSliceMockDBClient{}
	dbadapter.CommonDBClient = postMock

	jsonBody, err := json.Marshal(returned)
	if err != nil {
		t.Fatalf("failed to marshal the returned slice: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/config/v1/network-slice/"+testSliceName, bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	postRecorder := httptest.NewRecorder()
	router.ServeHTTP(postRecorder, req)

	if postRecorder.Code != http.StatusOK {
		t.Fatalf("posting back what the GET returned was refused with %d: %s",
			postRecorder.Code, postRecorder.Body.String())
	}
	if len(postMock.postData) == 0 {
		t.Fatal("expected the slice to be stored")
	}
	var storedAgain configmodels.Slice
	if err := json.Unmarshal(configmodels.MapToByte(postMock.postData[0][dataKey].(map[string]any)), &storedAgain); err != nil {
		t.Fatalf("failed to unmarshal the stored slice: %v", err)
	}
	if !reflect.DeepEqual(storedAgain.ApplicationFilteringRules, returned.ApplicationFilteringRules) {
		t.Errorf("posting back what a GET returned changed the rule: %+v was stored as %+v",
			returned.ApplicationFilteringRules, storedAgain.ApplicationFilteringRules)
	}
}
