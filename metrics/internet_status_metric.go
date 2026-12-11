package metrics

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"github.com/vokomarov/home-exporter/config"
	"github.com/vokomarov/home-exporter/telegram"
)

const MessageUp = `🟢 Internet back online in home %s`
const MessageDown = `🔴 Internet is offline in home %s`

// Port used when control hosts are probed over TCP (DNS resolvers accept TCP on 53).
const defaultControlTcpPort = "53"

var defaultControlHosts = []string{"1.1.1.1", "8.8.8.8"}

type InternetStatusMetric struct {
	lastStatus   InternetStatus
	stopCh       chan struct{}
	stopOnce     sync.Once
	name         string
	host         string
	port         string
	method       string
	retries      int
	timeout      time.Duration
	interval     time.Duration
	tgChatId     int64
	retryAmount  int
	controlHosts []string
	controlPort  string
	unknown      bool
	notifier     *notifier

	// Overridable in tests.
	pingHome    func() InternetStatus
	pingControl func(host string) error
	notify      func(up bool)
}

func NewInternetStatusMetric(config config.Home) *InternetStatusMetric {
	if !config.InternetStatus.Enabled {
		return nil
	}

	metric := &InternetStatusMetric{
		name:         config.Name,
		host:         config.InternetStatus.Host,
		port:         config.InternetStatus.Port,
		method:       config.InternetStatus.Method,
		retries:      config.InternetStatus.Retries,
		timeout:      time.Duration(config.InternetStatus.Timeout) * time.Second,
		interval:     time.Duration(config.InternetStatus.Interval) * time.Second,
		tgChatId:     config.TelegramChatId,
		controlHosts: config.InternetStatus.ControlHosts,
		controlPort:  defaultControlTcpPort,
		stopCh:       make(chan struct{}),
		lastStatus: InternetStatus{
			status: true,
		},
	}

	if len(metric.controlHosts) == 0 {
		metric.controlHosts = defaultControlHosts
	}

	metric.pingHome = metric.ping
	metric.pingControl = metric.pingControlHost
	metric.notifier = newNotifier(metric.telegramMessage, metric.log)
	metric.notify = metric.notifier.Notify

	return metric
}

func (m *InternetStatusMetric) Run() {
	m.log("Launching for %s://%s:%s [interval: %s] [timeout: %s] [retries: %d] [control: %v]", m.method, m.host, m.port, m.interval, m.timeout, m.retries, m.controlHosts)

	// Any exit path stops the notifier goroutine.
	defer m.stopOnce.Do(func() { close(m.stopCh) })

	go m.notifier.Run(m.stopCh)

	for {
		select {
		case <-m.stopCh:
			m.log("Stop signal received")
			return
		default:
		}

		m.step()

		if err := m.trackMetric(); err != nil {
			m.log("Unable to track metric, stopping: %v", err)
			return
		}

		select {
		case <-m.stopCh:
			m.log("Stop signal received")
			return
		case <-time.After(m.interval):
		}
	}
}

// step runs one probe round. A failed home probe counts toward DOWN only when
// a control host answers; otherwise the probe's own network is broken and the round is inconclusive.
func (m *InternetStatusMetric) step() {
	actual := m.pingHome()

	if actual.IsUp() == m.lastStatus.IsUp() {
		m.setUnknown(false, nil)
		m.retryAmount = 0
		return
	}

	if actual.IsUp() {
		m.setUnknown(false, nil)
		m.statusChange(actual)
		return
	}

	if !m.controlUp() {
		m.setUnknown(true, actual.Error())
		m.retryAmount = 0
		return
	}
	m.setUnknown(false, nil)

	if m.retryAmount >= m.retries {
		m.statusChange(actual)
		return
	}

	m.statusChangeRetry(actual)
}

func (m *InternetStatusMetric) setUnknown(unknown bool, err error) {
	if unknown == m.unknown {
		return
	}
	m.unknown = unknown

	if unknown {
		m.log("Control hosts unreachable, probe network is down; status UNKNOWN, skipping: %v", err)
	} else {
		m.log("Probe network recovered")
	}
}

// controlUp reports whether any control host answers.
func (m *InternetStatusMetric) controlUp() bool {
	results := make(chan error, len(m.controlHosts))
	for _, host := range m.controlHosts {
		go func(host string) { results <- m.pingControl(host) }(host)
	}

	up := false
	for range m.controlHosts {
		if <-results == nil {
			up = true
		}
	}

	return up
}

func (m *InternetStatusMetric) statusChange(actualStatus InternetStatus) {
	m.log("Detected status change %s => %s", m.lastStatus.String(), actualStatus.String())

	if m.tgChatId != 0 {
		m.notify(actualStatus.IsUp())
	}

	m.lastStatus = actualStatus
	m.retryAmount = 0

	if !actualStatus.IsUp() {
		m.log("Connection error: %v", actualStatus.Error())
	}
}

func (m *InternetStatusMetric) statusChangeRetry(actualStatus InternetStatus) {
	m.retryAmount++
	m.log("Possible status change %s => %s, retry %d", m.lastStatus.String(), actualStatus.String(), m.retryAmount)
}

func (m *InternetStatusMetric) trackMetric() error {
	metric, err := homeInternetStatus.GetMetricWithLabelValues(
		m.name,
		m.host,
		m.port,
		m.method,
	)
	if err != nil {
		return fmt.Errorf("fetching metric with label values error: %w", err)
	}

	metric.Set(m.lastStatus.MetricValue())

	return nil
}

func (m *InternetStatusMetric) Stop() {
	m.stopOnce.Do(func() { close(m.stopCh) })
	m.log("Sending stop signal")
}

func (m *InternetStatusMetric) log(format string, a ...any) {
	message := fmt.Sprintf(format, a...)
	log.Printf("[home=%s] Internet status monitor: %s\n", m.name, message)
}

func (m *InternetStatusMetric) ping() InternetStatus {
	switch m.method {
	case "tcp":
		return NewInternetStatus(m.pingTcp(m.host, m.port, m.timeout))
	case "icmp":
		return NewInternetStatus(m.pingIcmp(m.host, m.timeout))
	default:
		return NewInternetStatus(false, fmt.Errorf("unsupported method"))
	}
}

// pingControlHost probes a control host with the same method as the home probe.
func (m *InternetStatusMetric) pingControlHost(host string) error {
	var err error
	if m.method == "icmp" {
		_, err = m.pingIcmp(host, m.timeout)
	} else {
		_, err = m.pingTcp(host, m.controlPort, m.timeout)
	}

	return err
}

func (m *InternetStatusMetric) telegramMessage(up bool) error {
	message := fmt.Sprintf(MessageDown, m.name)
	if up {
		message = fmt.Sprintf(MessageUp, m.name)
	}

	if err := telegram.Bot.Send(message, m.tgChatId); err != nil {
		return fmt.Errorf("sending status change telegram message: %w", err)
	}

	m.log("Telegram message sent: %s", message)

	return nil
}

func (m *InternetStatusMetric) pingTcp(host, port string, timeout time.Duration) (bool, error) {
	address := net.JoinHostPort(host, port)

	conn, err := net.DialTimeout("tcp", address, timeout)
	if conn != nil {
		defer func(conn net.Conn) {
			err := conn.Close()
			if err != nil {
				m.log("Unable to close network connection: %v", err)
			}
		}(conn)
	}

	return conn != nil && err == nil, err
}

func (m *InternetStatusMetric) pingIcmp(host string, timeout time.Duration) (bool, error) {
	_, _, err := ICMPPing(host, timeout)
	return err == nil, err
}
