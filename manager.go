package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type ProcessState struct {
	Running      bool
	PID          int
	RestartCount int
	AutoRestart  bool
	LastExitErr  string
	StartedAt    time.Time
}

type K3sManager struct {
	k3sPath    string
	configPath string
	logPath    string

	mu           sync.Mutex
	cmd          *exec.Cmd
	job          windows.Handle
	logFile      *os.File
	stopping     bool
	autoRestart  bool
	restartCount int
	lastExitErr  string
	startedAt    time.Time
	stopCh       chan struct{}
	onChange     func()
}

func NewK3sManager(k3sPath, configPath, logPath string, onChange func()) *K3sManager {
	return &K3sManager{
		k3sPath:     k3sPath,
		configPath:  configPath,
		logPath:     logPath,
		autoRestart: true,
		onChange:    onChange,
	}
}

func (m *K3sManager) SetAutoRestart(enabled bool) {
	m.mu.Lock()
	m.autoRestart = enabled
	m.mu.Unlock()
}

func (m *K3sManager) State() ProcessState {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := ProcessState{
		RestartCount: m.restartCount,
		AutoRestart:  m.autoRestart,
		LastExitErr:  m.lastExitErr,
		StartedAt:    m.startedAt,
	}
	if m.cmd != nil && m.cmd.Process != nil {
		st.Running = true
		st.PID = m.cmd.Process.Pid
	}
	return st
}

func (m *K3sManager) Start() error {
	m.mu.Lock()
	if m.cmd != nil {
		m.mu.Unlock()
		return nil
	}
	m.stopping = false
	m.stopCh = make(chan struct{})
	err := m.startLocked()
	m.mu.Unlock()
	if m.onChange != nil {
		m.onChange()
	}
	return err
}

func (m *K3sManager) Stop() {
	m.mu.Lock()
	m.stopping = true
	if m.stopCh != nil {
		select {
		case <-m.stopCh:
		default:
			close(m.stopCh)
		}
	}
	cmd := m.cmd
	job := m.job
	m.mu.Unlock()

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if job != 0 {
		_ = windows.TerminateJobObject(job, 0)
	}

	// Wait briefly for process cleanup
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		running := m.cmd != nil
		m.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *K3sManager) Restart() error {
	m.Stop()
	return m.Start()
}

func (m *K3sManager) startLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.logPath), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(m.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	fmt.Fprintf(f, "\n=== k3s-tray starting %s server --config %s at %s ===\n",
		m.k3sPath, m.configPath, time.Now().Format(time.RFC3339))

	cmd := exec.Command(m.k3sPath, "server", "--config", m.configPath)
	cmd.Stdout = f
	cmd.Stderr = f
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}

	// Ensure bin dir is on PATH
	binDir := filepath.Dir(m.k3sPath)
	cmd.Env = append(os.Environ(), "PATH="+binDir+";"+os.Getenv("PATH"))

	if err := cmd.Start(); err != nil {
		f.Close()
		m.lastExitErr = err.Error()
		return err
	}

	job := attachKillOnCloseJob(cmd.Process.Pid)
	m.cmd = cmd
	m.job = job
	m.logFile = f
	m.startedAt = time.Now()
	m.lastExitErr = ""

	stopCh := m.stopCh
	go m.waitLoop(cmd, job, f, stopCh)
	return nil
}

func (m *K3sManager) waitLoop(cmd *exec.Cmd, job windows.Handle, f *os.File, stopCh chan struct{}) {
	err := cmd.Wait()
	_ = f.Close()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}

	m.mu.Lock()
	uptime := time.Since(m.startedAt)
	if m.cmd == cmd {
		m.cmd = nil
		m.job = 0
		m.logFile = nil
	}
	if err != nil {
		m.lastExitErr = err.Error()
	} else {
		m.lastExitErr = ""
	}
	shouldRestart := !m.stopping && m.autoRestart
	if uptime > 60*time.Second {
		m.restartCount = 0
	}
	if shouldRestart {
		m.restartCount++
	}
	backoff := 3 * time.Second
	if m.restartCount > 3 {
		backoff = 10 * time.Second
	}
	m.mu.Unlock()

	if m.onChange != nil {
		m.onChange()
	}

	if !shouldRestart {
		return
	}

	select {
	case <-stopCh:
		return
	case <-time.After(backoff):
	}

	m.mu.Lock()
	if !m.stopping && m.autoRestart && m.cmd == nil {
		_ = m.startLocked()
	}
	m.mu.Unlock()

	if m.onChange != nil {
		m.onChange()
	}
}

// attachKillOnCloseJob puts the child process in a Windows Job Object configured
// with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so k3s.exe never lingers as an orphan.
func attachKillOnCloseJob(pid int) windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}
