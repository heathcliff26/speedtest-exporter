package cache

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/heathcliff26/speedtest-exporter/pkg/speedtest"
)

// #nosec G101: File Paths, not credentials
var (
	serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
	serviceAccountTokenFile     = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	serviceAccountCaCertFile    = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"
)

const (
	configmapNameEnv   = "CACHE_CONFIGMAP_NAME"
	apiEndpointHostEnv = "KUBERNETES_SERVICE_HOST"
	apiEndpointPortEnv = "KUBERNETES_SERVICE_PORT_HTTPS"

	k8sCacheKey = "cache.json"
)

type ConfigMap struct {
	ObjectMetadata `json:"metadata"`
	Data           map[string]string `json:"data"`
}

type ObjectMetadata struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type k8sStorage struct {
	endpoint  string
	name      string
	namespace string

	client http.Client
}

// Initialize a new k8s storage using in-cluster setup
func NewK8sStorage() Storage {
	host := os.Getenv(apiEndpointHostEnv)
	port := os.Getenv(apiEndpointPortEnv)

	if host == "" || port == "" {
		slog.Error("Could not find kubernetes api endpoint", slog.String(apiEndpointHostEnv, host), slog.String(apiEndpointPortEnv, port))
		return nil
	}

	name := os.Getenv(configmapNameEnv)
	if name == "" {
		slog.Error("Could not read configmap name from environment variable '" + configmapNameEnv + "'")
	}

	ns, err := readFile(serviceAccountNamespaceFile)
	if err != nil {
		slog.Error("Failed to read pod namespace", slog.Any("error", err))
		return nil
	}

	caCert, err := os.ReadFile(serviceAccountCaCertFile)
	if err != nil {
		slog.Error("Failed to read CA certificate", slog.Any("error", err), slog.String("CA", serviceAccountCaCertFile))
		return nil
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caCert) {
		slog.Error("Failed to add CA Certificate")
		return nil
	}

	return &k8sStorage{
		endpoint:  fmt.Sprintf("https://%s:%s", host, port),
		name:      name,
		namespace: ns,
		client: http.Client{
			Timeout: time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs: roots,
				},
			},
		},
	}
}

// Retrieves the configmap from kubernetes api
// GET /api/v1/namespaces/{namespace}/configmaps/{name}
func (ks *k8sStorage) Read() (*speedtest.SpeedtestResult, error) {
	var cm ConfigMap
	status, err := ks.doRequest(http.MethodGet, fmt.Sprintf("/api/v1/namespaces/%s/configmaps/%s", ks.namespace, ks.name), nil, &cm)
	if status == http.StatusNotFound {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("failed to fetch configmap: %w", err)
	}

	cachedResult := &speedtest.SpeedtestResult{}
	err = cachedResult.UnmarshalJSON([]byte(cm.Data[k8sCacheKey]))
	if err != nil {
		return nil, fmt.Errorf("could not unmarshal cache data from configmap '%s/%s': %w", ks.namespace, ks.name, err)
	}
	return cachedResult, nil
}

// Patches or Creates the configmap in the kubernetes api
// PATCH /api/v1/namespaces/{namespace}/configmaps/{name}
// POST /api/v1/namespaces/{namespace}/configmaps
func (ks *k8sStorage) Write(result *speedtest.SpeedtestResult) error {
	data, err := result.MarshalJSON()
	if err != nil {
		return fmt.Errorf("could not marshal result to JSON: %w", err)
	}
	cm := &ConfigMap{
		Name:      ks.name,
		Namespace: ks.namespace,
		Data: map[string]string{
			k8sCacheKey: string(data),
		},
	}

	body, err := json.Marshal(cm)
	if err != nil {
		return fmt.Errorf("failed to marshal configmap: %w", err)
	}

	// Try patch first, since most of the time the configmap will already exist
	status, err := ks.doRequest(http.MethodPatch, fmt.Sprintf("/api/v1/namespaces/%s/configmaps/%s", ks.namespace, ks.name), bytes.NewReader(body), nil)
	if status != http.StatusNotFound && err != nil {
		return fmt.Errorf("failed to patch configmap '%s/%s': %w", ks.namespace, ks.name, err)
	}
	if err == nil {
		return nil
	}

	// Configmap does not exist, create instead
	_, err = ks.doRequest(http.MethodPost, fmt.Sprintf("/api/v1/namespaces/%s/configmaps", ks.namespace), bytes.NewReader(body), nil)
	if err != nil {
		return fmt.Errorf("failed to create configmap '%s/%s': %w", ks.namespace, ks.name, err)
	}
	return nil
}

// Send a request to the kubernetes api.
// Reads the token from file on every request.
func (ks *k8sStorage) doRequest(method string, uri string, body io.Reader, v interface{}) (int, error) {
	req, err := http.NewRequest(method, ks.endpoint+uri, body)
	if err != nil {
		return 0, fmt.Errorf("failed to create http request: %w", err)
	}

	req.Header.Add("Accept", "application/json")
	if body != nil {
		contentType := "application/json"
		if method == http.MethodPatch {
			contentType = "application/merge-patch+json"
		}
		req.Header.Set("Content-Type", contentType)
	}

	// Read the token, as it is rotatet.
	// More efficient than checking for token rotation,
	// as the client should only send a requests infrequently.
	token, err := readFile(serviceAccountTokenFile)
	if err != nil {
		return 0, fmt.Errorf("failed to read token: %w", err)
	}
	req.Header.Add("Authorization", "Bearer "+token)

	res, err := ks.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("failed to send request to '%s': %w", req.URL.String(), err)
	}
	defer res.Body.Close()

	if res.StatusCode >= 300 || res.StatusCode < 200 {
		buf, err := io.ReadAll(res.Body)
		if err != nil {
			return res.StatusCode, fmt.Errorf("request returned with '%s', failed to read body: %w", res.Status, err)
		}
		return res.StatusCode, fmt.Errorf("server responded with '%s': %s", res.Status, string(buf))
	}

	contentType := res.Header.Get("Content-Type")
	if contentType != "application/json" {
		return res.StatusCode, fmt.Errorf("request returned wrong Content-Type '%s', expected 'application/json'", contentType)
	}

	if v == nil {
		return res.StatusCode, nil
	}
	return res.StatusCode, json.UnmarshalRead(res.Body, v)
}

// Read and trim the file
func readFile(path string) (string, error) {
	// #nosec G304: Only called with hardcoded values
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("could not read '%s': %w", path, err)
	}

	ns := strings.TrimSpace(string(data))
	if len(ns) == 0 {
		return "", fmt.Errorf("could not read '%s', file was empty", path)
	}
	return ns, nil
}
