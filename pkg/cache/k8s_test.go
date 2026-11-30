package cache

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json/v2"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/heathcliff26/speedtest-exporter/pkg/speedtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/transport"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func TestNewK8sStorage(t *testing.T) {
	caCert, err := createCACertificate()
	require.NoError(t, err, "Should create CA certificate for test")

	tMatrix := []struct {
		Name             string
		Host             string
		Port             string
		ConfigMapName    string
		Namespace        string
		CACert           string
		ShouldInitialize bool
	}{
		{
			Name: "MissingHost",
			Port: "443",
		},
		{
			Name: "MissingPort",
			Host: "kubernetes",
		},
		{
			Name: "ReadNamespaceError",
			Host: "kubernetes",
			Port: "443",
		},
		{
			Name:      "ReadCAError",
			Host:      "kubernetes",
			Port:      "443",
			Namespace: "test-ns",
		},
		{
			Name:      "InvalidCACertificate",
			Host:      "kubernetes",
			Port:      "443",
			Namespace: "test-ns",
			CACert:    "not a certificate",
		},
		{
			Name:             "Success",
			Host:             "kubernetes",
			Port:             "443",
			ConfigMapName:    "test-config",
			Namespace:        " test-ns\n",
			CACert:           string(caCert),
			ShouldInitialize: true,
		},
		{
			Name:             "EmptyConfigMapName",
			Host:             "kubernetes",
			Port:             "443",
			Namespace:        "test-ns",
			CACert:           string(caCert),
			ShouldInitialize: true,
		},
	}

	for _, tCase := range tMatrix {
		t.Run(tCase.Name, func(t *testing.T) {
			require := require.New(t)
			assert := assert.New(t)

			t.Setenv(apiEndpointHostEnv, tCase.Host)
			t.Setenv(apiEndpointPortEnv, tCase.Port)
			t.Setenv(configmapNameEnv, tCase.ConfigMapName)

			dir := t.TempDir()
			oldNamespaceFile := serviceAccountNamespaceFile
			oldCACertFile := serviceAccountCaCertFile
			serviceAccountNamespaceFile = filepath.Join(dir, "namespace")
			serviceAccountCaCertFile = filepath.Join(dir, "ca.crt")
			t.Cleanup(func() {
				serviceAccountNamespaceFile = oldNamespaceFile
				serviceAccountCaCertFile = oldCACertFile
			})

			if tCase.Namespace != "" {
				writeFile(t, serviceAccountNamespaceFile, tCase.Namespace)
			}
			if tCase.CACert != "" {
				writeFile(t, serviceAccountCaCertFile, tCase.CACert)
			}

			storage := NewK8sStorage()
			if !tCase.ShouldInitialize {
				assert.Nil(storage, "Should return nil when initialization fails")
				return
			}

			ks, ok := storage.(*k8sStorage)
			require.True(ok, "Should return Kubernetes storage")
			assert.Equal("https://kubernetes:443", ks.endpoint, "Should use configured endpoint")
			assert.Equal(tCase.ConfigMapName, ks.name, "Should use configured ConfigMap name")
			assert.Equal("test-ns", ks.namespace, "Should have namespace")
			assert.Equal(time.Second, ks.client.Timeout, "Should set client timeout")

			transport, ok := ks.client.Transport.(*http.Transport)
			require.True(ok, "Should configure HTTP transport")
			require.NotNil(transport.TLSClientConfig, "Should configure TLS")
			require.NotNil(transport.TLSClientConfig.RootCAs, "Should configure trusted CA certificates")
		})
	}
}

func TestDoRequest(t *testing.T) {
	t.Run("SuccessGet", func(t *testing.T) {
		require := require.New(t)

		server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			require.Equal(http.MethodGet, req.Method, "Should use correct method")
			require.Equal("/api/v1/namespaces/testns/configmaps", req.URL.RequestURI(), "Should have correct uri")
			require.Equal("Bearer token", req.Header.Get("Authorization"), "Should have token")
			require.Equal("application/json", req.Header.Get("Accept"), "Should set Accept header")

			res.Header().Add("Content-Type", "application/json")
			res.WriteHeader(http.StatusOK)
			_, err := res.Write([]byte(`{"message":"test"}`))
			require.NoError(err, "Should send response")
		}))
		t.Cleanup(server.Close)

		createTokenFile(t, "token")
		ks := &k8sStorage{endpoint: server.URL}
		var response struct {
			Message string `json:"message"`
		}

		status, err := ks.doRequest(http.MethodGet, "/api/v1/namespaces/testns/configmaps", nil, &response)
		require.NoError(err, "Should send request")
		require.Equal(http.StatusOK, status, "Should return expected status")
		require.Equal("test", response.Message, "Should return message")
	})
	t.Run("SuccessPost", func(t *testing.T) {
		require := require.New(t)

		expectedCM := ConfigMap{
			Name:      "test-config",
			Namespace: "test-ns",
			Data:      map[string]string{"example": "data"},
		}

		server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			require.Equal(http.MethodPost, req.Method, "Should use correct method")
			require.Equal("/api/v1/namespaces/testns/configmaps", req.URL.RequestURI(), "Should have correct uri")
			require.Equal("Bearer token", req.Header.Get("Authorization"), "Should have token")
			require.Equal("application/json", req.Header.Get("Accept"), "Should set Accept header")
			require.Equal("application/json", req.Header.Get("Content-Type"), "Should set Content-Type header")

			var cm ConfigMap
			require.NoError(json.UnmarshalRead(req.Body, &cm), "Should parse request body")
			require.Equal(expectedCM, cm, "Request body should match")

			res.Header().Add("Content-Type", "application/json")
			res.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(server.Close)

		createTokenFile(t, "token")
		ks := &k8sStorage{endpoint: server.URL}

		body, err := json.Marshal(expectedCM)
		require.NoError(err, "Should marshal configmap")

		status, err := ks.doRequest(http.MethodPost, "/api/v1/namespaces/testns/configmaps", bytes.NewReader(body), nil)
		require.NoError(err, "Should send request")
		require.Equal(http.StatusOK, status, "Should return expected status")
	})
	t.Run("SuccessPatch", func(t *testing.T) {
		require := require.New(t)

		expectedCM := ConfigMap{
			Name:      "test-config",
			Namespace: "test-ns",
			Data:      map[string]string{"example": "data"},
		}

		server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			require.Equal(http.MethodPatch, req.Method, "Should use correct method")
			require.Equal("/api/v1/namespaces/testns/configmaps", req.URL.RequestURI(), "Should have correct uri")
			require.Equal("Bearer token", req.Header.Get("Authorization"), "Should have token")
			require.Equal("application/json", req.Header.Get("Accept"), "Should set Accept header")
			require.Equal("application/merge-patch+json", req.Header.Get("Content-Type"), "Should set Content-Type header")

			var cm ConfigMap
			require.NoError(json.UnmarshalRead(req.Body, &cm), "Should parse request body")
			require.Equal(expectedCM, cm, "Request body should match")

			res.Header().Add("Content-Type", "application/json")
			res.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(server.Close)

		createTokenFile(t, "token")
		ks := &k8sStorage{endpoint: server.URL}

		body, err := json.Marshal(expectedCM)
		require.NoError(err, "Should marshal configmap")

		status, err := ks.doRequest(http.MethodPatch, "/api/v1/namespaces/testns/configmaps", bytes.NewReader(body), nil)
		require.NoError(err, "Should send request")
		require.Equal(http.StatusOK, status, "Should return expected status")
	})
	t.Run("ErrorCreateRequest", func(t *testing.T) {
		assert := assert.New(t)
		ks := &k8sStorage{endpoint: "foo"}

		status, err := ks.doRequest(http.MethodGet, "\n", nil, nil)
		assert.ErrorContains(err, "failed to create http request")
		assert.Empty(status, "Should return empty status")
	})
	t.Run("ErrorReadToken", func(t *testing.T) {
		assert := assert.New(t)
		ks := &k8sStorage{endpoint: "https://localhost:6666"}

		status, err := ks.doRequest(http.MethodGet, "/api/v1/namespaces/testns/configmaps", nil, nil)
		assert.ErrorContains(err, "failed to read token")
		assert.Empty(status, "Should return empty status")
	})
	t.Run("ErrorTransport", func(t *testing.T) {
		assert := assert.New(t)
		ks := &k8sStorage{endpoint: "https://localhost:6666"}
		createTokenFile(t, "token")

		status, err := ks.doRequest(http.MethodGet, "/api/v1/namespaces/testns/configmaps", nil, nil)
		assert.ErrorContains(err, "failed to send request to ")
		assert.Empty(status, "Should return empty status")
	})
	t.Run("ErrorMissingContentType", func(t *testing.T) {
		require := require.New(t)

		server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
			res.Header().Add("Content-Type", "text/plain")
			res.WriteHeader(http.StatusOK)
			_, err := res.Write([]byte("not json"))
			require.NoError(err, "Should send response")
		}))
		t.Cleanup(server.Close)

		ks := &k8sStorage{endpoint: server.URL}
		createTokenFile(t, "token")

		_, err := ks.doRequest(http.MethodGet, "/api/v1/namespaces/testns/configmaps", nil, nil)
		require.ErrorContains(err, "request returned wrong Content-Type 'text/plain', expected 'application/json'")
	})
	t.Run("ErrorResponse", func(t *testing.T) {
		require := require.New(t)

		server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
			res.Header().Add("Content-Type", "application/json")
			res.WriteHeader(http.StatusBadRequest)
			_, err := res.Write([]byte("some error message"))
			require.NoError(err, "Should send response")
		}))
		t.Cleanup(server.Close)

		ks := &k8sStorage{endpoint: server.URL}
		createTokenFile(t, "token")

		status, err := ks.doRequest(http.MethodGet, "/api/v1/namespaces/testns/configmaps", nil, nil)
		require.ErrorContains(err, "server responded with '400 Bad Request': some error message")
		require.Equal(http.StatusBadRequest, status, "Should return 400 status code")
	})
}

func TestReadFileEmpty(t *testing.T) {
	assert := assert.New(t)

	path := filepath.Join(t.TempDir(), "empty-file")
	expectedError := fmt.Sprintf("could not read '%s', file was empty", path)

	writeFile(t, path, "")

	value, err := readFile(path)
	assert.ErrorContains(err, expectedError)
	assert.Empty(value)
}

func TestK8sRead(t *testing.T) {
	t.Run("NoCache", func(t *testing.T) {
		t.Parallel()
		require := require.New(t)
		ks, _ := setupTestEnv(t)

		res, err := ks.Read()
		require.NoError(err, "Should not error when no configmap exists")
		require.Nil(res, "Should not return a result")
	})
	t.Run("Cache", func(t *testing.T) {
		t.Parallel()
		require := require.New(t)
		ks, c := setupTestEnv(t)

		expectedRes := speedtest.NewFailedSpeedtestResult()
		data, err := expectedRes.MarshalJSON()
		require.NoError(err, "Should marshal result")

		cm := &corev1.ConfigMap{
			Name:      ks.name,
			Namespace: ks.namespace,
			Data:      map[string]string{k8sCacheKey: string(data)},
		}
		err = c.Create(t.Context(), cm)
		require.NoError(err, "Should create configmap")

		res, err := ks.Read()
		require.NoError(err, "Should not error when no configmap exists")
		require.Equal(expectedRes, res, "Should return correct result")
	})
	t.Run("ParseError", func(t *testing.T) {
		t.Parallel()
		require := require.New(t)
		ks, c := setupTestEnv(t)

		cm := &corev1.ConfigMap{
			Name:      ks.name,
			Namespace: ks.namespace,
			Data:      map[string]string{k8sCacheKey: "not json"},
		}
		err := c.Create(t.Context(), cm)
		require.NoError(err, "Should create configmap")

		res, err := ks.Read()
		require.ErrorContains(err, "could not unmarshal cache data from configmap", "Should return error")
		require.Nil(res, "Should not return a result")
	})
	t.Run("RequestError", func(t *testing.T) {
		require := require.New(t)

		ks := &k8sStorage{
			endpoint:  "invalid-endpoint",
			name:      "test-config",
			namespace: "test-ns",
		}

		res, err := ks.Read()
		require.ErrorContains(err, "failed to fetch configmap: ", "Should return error")
		require.Nil(res, "Should not return a result")
	})
}

func TestK8sWrite(t *testing.T) {
	t.Run("Create", func(t *testing.T) {
		t.Parallel()
		require := require.New(t)
		ks, _ := setupTestEnv(t)

		expectedRes := speedtest.NewFailedSpeedtestResult()

		err := ks.Write(expectedRes)
		require.NoError(err, "Should create result")

		res, err := ks.Read()
		require.NoError(err, "Should not error when no configmap exists")
		require.Equal(expectedRes, res, "Should return correct result")
	})
	t.Run("Patch", func(t *testing.T) {
		t.Parallel()
		require := require.New(t)
		ks, c := setupTestEnv(t)

		expectedRes := speedtest.NewFailedSpeedtestResult()

		cm := &corev1.ConfigMap{
			Name:      ks.name,
			Namespace: ks.namespace,
			Data:      map[string]string{k8sCacheKey: "stale data"},
		}
		err := c.Create(t.Context(), cm)
		require.NoError(err, "Should create configmap")

		err = ks.Write(expectedRes)
		require.NoError(err, "Should patch result")

		res, err := ks.Read()
		require.NoError(err, "Should not error when no configmap exists")
		require.Equal(expectedRes, res, "Should return correct result")
	})
	t.Run("PatchError", func(t *testing.T) {
		require := require.New(t)

		ks := &k8sStorage{
			endpoint:  "invalid-endpoint",
			name:      "test-config",
			namespace: "test-ns",
		}

		err := ks.Write(speedtest.NewFailedSpeedtestResult())
		require.ErrorContains(err, "failed to patch configmap", "Should return correct error")
	})
	t.Run("CreateError", func(t *testing.T) {
		require := require.New(t)

		server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
			res.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(server.Close)

		createTokenFile(t, "token")

		ks := &k8sStorage{
			endpoint:  server.URL,
			name:      "test-config",
			namespace: "test-ns",
		}

		err := ks.Write(speedtest.NewFailedSpeedtestResult())
		require.ErrorContains(err, "failed to create configmap", "Should return correct error")
	})
}

func createCACertificate() ([]byte, error) {
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return nil, err
	}

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}), nil
}

func createTokenFile(t *testing.T, token string) {
	t.Helper()

	oldPath := serviceAccountTokenFile
	serviceAccountTokenFile = filepath.Join(t.TempDir(), "token")
	t.Cleanup(func() {
		serviceAccountTokenFile = oldPath
	})

	writeFile(t, serviceAccountTokenFile, token)
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), 0644)
	require.NoError(t, err, "Should write file")
}

func setupTestEnv(t *testing.T) (*k8sStorage, client.Client) {
	t.Helper()
	require := require.New(t)

	testEnv := &envtest.Environment{
		BinaryAssetsDirectory:       "../../bin",
		DownloadBinaryAssets:        true,
		DownloadBinaryAssetsVersion: "1.37.0",
	}
	config, err := testEnv.Start()
	require.NoError(err, "Should start envtest")
	t.Cleanup(func() {
		err := testEnv.Stop()
		require.NoError(err, "Should stop envtest")
	})

	k8sClient, err := client.New(config, client.Options{})
	require.NoError(err, "Should create API client")

	createTokenFile(t, "foo")

	transportConfig := transport.Config{
		TLS: transport.TLSConfig{
			CAData:   config.CAData,
			CertData: config.CertData,
			KeyData:  config.KeyData,
		},
	}
	tlsConfig, err := transport.TLSConfigFor(&transportConfig)
	require.NoError(err, "Should convert TLSConfig")

	ks := &k8sStorage{
		endpoint:  strings.TrimSuffix(config.Host, "/"),
		name:      "test-config",
		namespace: "test-ns",
		client: http.Client{
			Timeout: time.Second,
			Transport: &http.Transport{
				TLSClientConfig: tlsConfig,
			},
		},
	}

	ns := &corev1.Namespace{
		Name: ks.namespace,
	}
	err = k8sClient.Create(t.Context(), ns)
	require.NoError(err, "Should create test namespace")

	return ks, k8sClient
}
