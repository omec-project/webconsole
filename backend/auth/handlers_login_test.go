// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2024 Canonical Ltd

package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/omec-project/webconsole/configmodels"
	"github.com/omec-project/webconsole/dbadapter"
	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/bcrypt"
)

const (
	testUserJohndoe = "johndoe"
	testUserJanedoe = "janedoe"
	passwordKey     = "password"
	roleKey         = "role"
	testLoginBody   = `{"username":"testuser", "password":"password123"}`
)

type MockMongoClientEmptyDB struct {
	dbadapter.DBInterface
}

type MockMongoClientDBError struct {
	dbadapter.DBInterface
}

type MockMongoClientInvalidUser struct {
	dbadapter.DBInterface
}

type MockMongoClientSuccess struct {
	dbadapter.DBInterface
}

type MockMongoClientRegularUser struct {
	dbadapter.DBInterface
}

// MinCost keeps these test fixtures fast: DefaultCost is deliberately expensive and only matters for production hashing.
func hashPassword(password string) string {
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		return ""
	}
	return string(hashed)
}

func (db *MockMongoClientEmptyDB) RestfulAPIGetOne(collName string, filter bson.M) (map[string]any, error) {
	return map[string]any{}, nil
}

func (db *MockMongoClientEmptyDB) RestfulAPIGetMany(coll string, filter bson.M) ([]map[string]any, error) {
	var results []map[string]any
	return results, nil
}

func (db *MockMongoClientEmptyDB) RestfulAPIPost(collName string, filter bson.M, postData map[string]any) (bool, error) {
	return true, nil
}

func (db *MockMongoClientEmptyDB) RestfulAPIPostMany(collName string, filter bson.M, postDataArray []any) error {
	return nil
}

func (db *MockMongoClientEmptyDB) RestfulAPICount(collName string, filter bson.M) (int64, error) {
	return 0, nil
}

func (db *MockMongoClientDBError) RestfulAPIGetOne(coll string, filter bson.M) (map[string]any, error) {
	return nil, errors.New("DB error")
}

func (db *MockMongoClientDBError) RestfulAPIGetMany(coll string, filter bson.M) ([]map[string]any, error) {
	return nil, errors.New("DB error")
}

func (db *MockMongoClientDBError) RestfulAPIPost(collName string, filter bson.M, postData map[string]any) (bool, error) {
	return false, errors.New("DB error")
}

func (db *MockMongoClientDBError) RestfulAPICount(collName string, filter bson.M) (int64, error) {
	return 0, errors.New("DB error")
}

func (db *MockMongoClientInvalidUser) RestfulAPIGetOne(collName string, filter bson.M) (map[string]any, error) {
	rawUser := map[string]any{
		usernameKey: testUserJohndoe,
		passwordKey: 1234,
		roleKey:     "a",
	}
	return rawUser, nil
}

func (db *MockMongoClientInvalidUser) RestfulAPIGetMany(coll string, filter bson.M) ([]map[string]any, error) {
	rawUsers := []map[string]any{
		{usernameKey: testUserJohndoe, passwordKey: 1234, roleKey: "a"},
		{usernameKey: testUserJanedoe, passwordKey: hashPassword("Password123"), roleKey: 1},
	}
	return rawUsers, nil
}

func (db *MockMongoClientSuccess) RestfulAPIGetOne(coll string, filter bson.M) (map[string]any, error) {
	rawUser := map[string]any{
		usernameKey: testUserJanedoe, passwordKey: hashPassword("password123!"), roleKey: 1,
	}
	return rawUser, nil
}

func (db *MockMongoClientSuccess) RestfulAPIGetMany(coll string, filter bson.M) ([]map[string]any, error) {
	rawUsers := []map[string]any{
		{usernameKey: testUserJohndoe, passwordKey: hashPassword(".password123"), roleKey: 0},
		{usernameKey: testUserJanedoe, passwordKey: hashPassword("password123"), roleKey: 1},
	}
	return rawUsers, nil
}

func (db *MockMongoClientSuccess) RestfulAPIPost(collName string, filter bson.M, postData map[string]any) (bool, error) {
	return true, nil
}

func (db *MockMongoClientSuccess) RestfulAPICount(collName string, filter bson.M) (int64, error) {
	return 5, nil
}

func (db *MockMongoClientRegularUser) RestfulAPIGetOne(coll string, filter bson.M) (map[string]any, error) {
	rawUser := map[string]any{
		usernameKey: testUserJohndoe, passwordKey: hashPassword("password-123"), roleKey: 0,
	}
	return rawUser, nil
}

func (db *MockMongoClientRegularUser) RestfulAPIDeleteOne(collName string, filter bson.M) error {
	return nil
}

func TestLogin_FailureCases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	mockJWTSecret := []byte("mockSecret")
	AddAuthenticationService(router, mockJWTSecret)

	testCases := []struct {
		dbAdapter    dbadapter.DBInterface
		name         string
		inputData    string
		expectedBody string
		expectedCode int
	}{
		{
			name:         "InvalidDataProvided",
			dbAdapter:    &MockMongoClientSuccess{},
			inputData:    `{"username":"testuser", "password": 123}`,
			expectedCode: http.StatusBadRequest,
			expectedBody: fmt.Sprintf(`{"error":"%s"}`, errorInvalidDataProvided),
		},
		{
			name:         "NoUsernameProvided",
			dbAdapter:    &MockMongoClientSuccess{},
			inputData:    `{"password": "123"}`,
			expectedCode: http.StatusBadRequest,
			expectedBody: fmt.Sprintf(`{"error":"%s"}`, errorMissingUsername),
		},
		{
			name:         "NoPasswordProvided",
			dbAdapter:    &MockMongoClientSuccess{},
			inputData:    `{"username":"testuser"}`,
			expectedCode: http.StatusBadRequest,
			expectedBody: fmt.Sprintf(`{"error":"%s"}`, errorMissingPassword),
		},
		{
			name:         "DBError",
			dbAdapter:    &MockMongoClientDBError{},
			inputData:    testLoginBody,
			expectedCode: http.StatusInternalServerError,
			expectedBody: fmt.Sprintf(`{"error":"%s"}`, errorRetrieveUserAccount),
		},
		{
			name:         "UserNotFound",
			dbAdapter:    &MockMongoClientEmptyDB{},
			inputData:    testLoginBody,
			expectedCode: http.StatusUnauthorized,
			expectedBody: fmt.Sprintf(`{"error":"%s"}`, errorIncorrectCredentials),
		},
		{
			name:         "InvalidUserObtainedFromDB",
			dbAdapter:    &MockMongoClientInvalidUser{},
			inputData:    testLoginBody,
			expectedCode: http.StatusInternalServerError,
			expectedBody: fmt.Sprintf(`{"error":"%s"}`, errorRetrieveUserAccount),
		},
		{
			name:         "IncorrectPassword",
			dbAdapter:    &MockMongoClientSuccess{},
			inputData:    `{"username":"testuser", "password":"a-password"}`,
			expectedCode: http.StatusUnauthorized,
			expectedBody: fmt.Sprintf(`{"error":"%s"}`, errorIncorrectCredentials),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dbadapter.WebuiDBClient = tc.dbAdapter
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/login", strings.NewReader(tc.inputData))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)

			if tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`", tc.expectedCode, w.Code)
			}
			if w.Body.String() != tc.expectedBody {
				t.Errorf("expected `%v`, got `%v`", tc.expectedBody, w.Body.String())
			}
		})
	}
}

func TestLogin_SuccessCases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	mockJWTSecret := []byte("mockSecret")
	AddAuthenticationService(router, mockJWTSecret)

	testCases := []struct {
		dbAdapter        dbadapter.DBInterface
		name             string
		inputData        string
		expectedUsername string
		expectedCode     int
		expectedRole     int
	}{
		{
			name:             "Success_AdminUser",
			dbAdapter:        &MockMongoClientSuccess{},
			inputData:        `{"username":"janedoe", "password":"password123!"}`,
			expectedCode:     http.StatusOK,
			expectedUsername: testUserJanedoe,
			expectedRole:     configmodels.AdminRole,
		},
		{
			name:             "Success_RegularUser",
			dbAdapter:        &MockMongoClientRegularUser{},
			inputData:        `{"username":"johndoe", "password":"password-123"}`,
			expectedCode:     http.StatusOK,
			expectedUsername: testUserJohndoe,
			expectedRole:     configmodels.UserRole,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dbadapter.WebuiDBClient = tc.dbAdapter
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/login", strings.NewReader(tc.inputData))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)

			if tc.expectedCode != w.Code {
				t.Errorf("expected `%v`, got `%v`", tc.expectedCode, w.Code)
			}
			var respondeData map[string]string
			err = json.Unmarshal(w.Body.Bytes(), &respondeData)
			if err != nil {
				t.Errorf("unable to unmarshal response`%v`", w.Body.String())
			}

			responseToken, exists := respondeData["token"]
			if !exists {
				t.Errorf("unable to unmarshal response`%v`", w.Body.String())
			}

			token, parseErr := jwt.Parse(responseToken, func(token *jwt.Token) (any, error) {
				if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
				}
				return mockJWTSecret, nil
			})
			if parseErr != nil {
				t.Errorf("error parsing JWT: %v", parseErr)
				return
			}
			if claims, ok := token.Claims.(jwt.MapClaims); ok && token.Valid {
				if claims["username"] != tc.expectedUsername {
					t.Errorf("expected `%v` username, got `%v`", tc.expectedUsername, claims["username"])
				} else if int(claims["role"].(float64)) != tc.expectedRole {
					t.Errorf("expected `%v` role, got `%v`", tc.expectedRole, claims["role"])
				}
			} else {
				t.Errorf("invalid JWT token or JWT claims are not readable")
			}
		})
	}
}

func TestGenerateJWT_ExpiresOneHourAfterIssue(t *testing.T) {
	secret := []byte("test-secret")
	before := time.Now().Truncate(time.Second)
	tokenString, err := GenerateJWT(testUserJohndoe, 1, secret)
	if err != nil {
		t.Fatalf("GenerateJWT failed: %v", err)
	}
	after := time.Now()

	claims := &jwtWebconsoleClaims{}
	if _, err = jwt.ParseWithClaims(tokenString, claims, func(*jwt.Token) (any, error) { return secret, nil }); err != nil {
		t.Fatalf("error parsing JWT: %v", err)
	}
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		t.Fatalf("expected an exp claim, got %v (err %v)", exp, err)
	}
	if exp.Before(before.Add(time.Hour)) || exp.After(after.Add(time.Hour)) {
		t.Errorf("expected exp between %v and %v, got %v", before.Add(time.Hour), after.Add(time.Hour), exp.Time)
	}
	if claims.Username != testUserJohndoe || claims.Role != 1 {
		t.Errorf("expected username %q role 1, got %q role %d", testUserJohndoe, claims.Username, claims.Role)
	}
}
