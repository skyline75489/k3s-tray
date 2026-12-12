package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type K3sStatus struct {
	APIReady           bool
	APIStatusText      string
	APIEndpoints       []string
	EtcdHealthy        bool
	EtcdHasLeader      bool
	EtcdIsLeader       bool
	EtcdIsLearner      bool
	EtcdStatusText     string
	EtcdDBSizeBytes    float64
	EtcdDBInUseBytes   float64
	EtcdProposals      float64
	EtcdLeaderChanges  float64
	EtcdMembersHealthy int
	LogTail            string
	CheckedAt          time.Time
}

type StatusChecker struct {
	apiURL         string
	etcdMetricsURL string
	kubeconfigPath string
	logPath        string
	insecureClient *http.Client
	plainClient    *http.Client
	kubeClient     *http.Client
	kubeMtime      time.Time
}

func NewStatusChecker(apiURL, etcdMetricsURL, kubeconfigPath, logPath string) *StatusChecker {
	return &StatusChecker{
		apiURL:         strings.TrimRight(apiURL, "/"),
		etcdMetricsURL: strings.TrimRight(etcdMetricsURL, "/"),
		kubeconfigPath: kubeconfigPath,
		logPath:        logPath,
		insecureClient: &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
		},
		plainClient: &http.Client{
			Timeout: 2 * time.Second,
		},
	}
}

func (sc *StatusChecker) Check(ctx context.Context) K3sStatus {
	st := K3sStatus{CheckedAt: time.Now()}

	// 1. Check local K3s API /readyz using kubeconfig client cert
	apiClient, err := sc.getKubeClient()
	if err != nil {
		apiClient = sc.insecureClient
	}
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, sc.apiURL+"/readyz", nil); err == nil {
		resp, err := apiClient.Do(req)
		if err != nil {
			st.APIStatusText = "Unreachable"
		} else {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				st.APIReady = true
				st.APIStatusText = "Ready"
			} else {
				st.APIStatusText = fmt.Sprintf("HTTP %d", resp.StatusCode)
			}
		}
	}

	// 2. Check embedded etcd /health & /metrics
	sc.checkEtcd(ctx, &st)

	// 3. Check control-plane endpoints (kubernetes service)
	if st.APIReady {
		sc.checkEndpoints(ctx, &st)
	}

	// 4. Tail recent k3s.log lines
	st.LogTail = tailFile(sc.logPath, 24)
	return st
}

func (sc *StatusChecker) checkEtcd(ctx context.Context, st *K3sStatus) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sc.etcdMetricsURL+"/health", nil)
	if err != nil {
		st.EtcdStatusText = "Error"
		return
	}
	resp, err := sc.plainClient.Do(req)
	if err != nil {
		st.EtcdStatusText = "Unreachable"
		return
	}
	var healthBody struct {
		Health string `json:"health"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&healthBody)
	resp.Body.Close()
	st.EtcdHealthy = strings.EqualFold(healthBody.Health, "true")

	if mReq, err := http.NewRequestWithContext(ctx, http.MethodGet, sc.etcdMetricsURL+"/metrics", nil); err == nil {
		if mResp, err := sc.plainClient.Do(mReq); err == nil {
			scanner := bufio.NewScanner(mResp.Body)
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "#") || line == "" {
					continue
				}
				fields := strings.Fields(line)
				if len(fields) < 2 {
					continue
				}
				val, err := strconv.ParseFloat(fields[1], 64)
				if err != nil {
					continue
				}
				switch fields[0] {
				case "etcd_server_has_leader":
					st.EtcdHasLeader = val >= 1
				case "etcd_server_is_leader":
					st.EtcdIsLeader = val >= 1
				case "etcd_server_is_learner":
					st.EtcdIsLearner = val >= 1
				case "etcd_mvcc_db_total_size_in_bytes":
					st.EtcdDBSizeBytes = val
				case "etcd_mvcc_db_total_size_in_use_in_bytes":
					st.EtcdDBInUseBytes = val
				case "etcd_server_proposals_committed_total":
					st.EtcdProposals = val
				case "etcd_server_leader_changes_seen_total":
					st.EtcdLeaderChanges = val
				}
			}
			mResp.Body.Close()
		}
	}

	switch {
	case !st.EtcdHealthy:
		st.EtcdStatusText = "Unhealthy"
	case !st.EtcdHasLeader:
		st.EtcdStatusText = "No Leader"
	case st.EtcdIsLeader:
		st.EtcdStatusText = "Healthy (Leader)"
	case st.EtcdIsLearner:
		st.EtcdStatusText = "Healthy (Learner)"
	default:
		st.EtcdStatusText = "Healthy (Follower)"
	}
}

type kubeConfigFile struct {
	Clusters []struct {
		Cluster struct {
			CAData string `yaml:"certificate-authority-data"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Users []struct {
		User struct {
			ClientCertData string `yaml:"client-certificate-data"`
			ClientKeyData  string `yaml:"client-key-data"`
		} `yaml:"user"`
	} `yaml:"users"`
}

func (sc *StatusChecker) getKubeClient() (*http.Client, error) {
	info, err := os.Stat(sc.kubeconfigPath)
	if err != nil {
		return nil, err
	}
	if sc.kubeClient != nil && info.ModTime().Equal(sc.kubeMtime) {
		return sc.kubeClient, nil
	}
	raw, err := os.ReadFile(sc.kubeconfigPath)
	if err != nil {
		return nil, err
	}
	var kc kubeConfigFile
	if err := yaml.Unmarshal(raw, &kc); err != nil {
		return nil, err
	}
	if len(kc.Clusters) == 0 || len(kc.Users) == 0 {
		return nil, fmt.Errorf("incomplete kubeconfig")
	}
	caPEM, err := base64.StdEncoding.DecodeString(kc.Clusters[0].Cluster.CAData)
	if err != nil {
		return nil, err
	}
	certPEM, err := base64.StdEncoding.DecodeString(kc.Users[0].User.ClientCertData)
	if err != nil {
		return nil, err
	}
	keyPEM, err := base64.StdEncoding.DecodeString(kc.Users[0].User.ClientKeyData)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	sc.kubeClient = &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:      pool,
				Certificates: []tls.Certificate{cert},
			},
		},
	}
	sc.kubeMtime = info.ModTime()
	return sc.kubeClient, nil
}

func (sc *StatusChecker) checkEndpoints(ctx context.Context, st *K3sStatus) {
	client, err := sc.getKubeClient()
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sc.apiURL+"/api/v1/namespaces/default/endpoints/kubernetes", nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	var ep struct {
		Subsets []struct {
			Addresses []struct {
				IP string `json:"ip"`
			} `json:"addresses"`
		} `json:"subsets"`
	}
	if json.NewDecoder(resp.Body).Decode(&ep) == nil {
		for _, sub := range ep.Subsets {
			for _, addr := range sub.Addresses {
				st.APIEndpoints = append(st.APIEndpoints, addr.IP)
			}
		}
	}
}

func tailFile(path string, maxLines int) string {
	f, err := os.Open(path)
	if err != nil {
		return "(log file not created yet)"
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return "(empty)"
	}
	const maxRead = 12 * 1024
	offset := info.Size() - maxRead
	if offset < 0 {
		offset = 0
	}
	_, _ = f.Seek(offset, io.SeekStart)
	data, err := io.ReadAll(f)
	if err != nil {
		return "(read error)"
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	// drop trailing empty line
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func formatBytes(b float64) string {
	switch {
	case b <= 0:
		return "-"
	case b >= 1024*1024*1024:
		return fmt.Sprintf("%.2f GB", b/(1024*1024*1024))
	case b >= 1024*1024:
		return fmt.Sprintf("%.1f MB", b/(1024*1024))
	default:
		return fmt.Sprintf("%.0f KB", b/1024)
	}
}
