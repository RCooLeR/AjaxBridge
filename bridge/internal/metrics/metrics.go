package metrics

import (
	"regexp"
	"strconv"
	"sync/atomic"

	"github.com/RCooLeR/AjaxBridge/internal/event"
	"github.com/RCooLeR/AjaxBridge/internal/forward"
	"github.com/RCooLeR/AjaxBridge/internal/state"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

var schedulerRuntimeMetrics = regexp.MustCompile(`^/sched/(goroutines-created|goroutines/(not-in-go|runnable|running|waiting)|threads/total):`)

type Metrics struct {
	eventsTotal     *prometheus.CounterVec
	parseErrors     *prometheus.CounterVec
	forwardTotal    *prometheus.CounterVec
	forwardDuration *prometheus.HistogramVec

	siaSnapshot *siaSnapshotCollector

	jeedomMessages    prometheus.Counter
	jeedomParseErrors prometheus.Counter
	jeedomEmptyValues prometheus.Counter
	jeedomSnapshot    *jeedomCollector
}

// siaSnapshotCollector reads one atomic state.Snapshot per scrape so concurrent
// updates can never produce torn scrapes or drop active series mid-update.
type siaSnapshotCollector struct {
	snapshot         atomic.Pointer[state.Snapshot]
	accountOnline    *prometheus.Desc
	accountArmed     *prometheus.Desc
	accountNightMode *prometheus.Desc
	accountPartial   *prometheus.Desc
	accountAlarm     *prometheus.Desc
	accountTamper    *prometheus.Desc
	accountTrouble   *prometheus.Desc
	accountLastEvent *prometheus.Desc
	accountLastPing  *prometheus.Desc
	zoneAlarm        *prometheus.Desc
	zoneAlarmLast    *prometheus.Desc
	zoneTamper       *prometheus.Desc
	zoneTamperLast   *prometheus.Desc
	zoneTrouble      *prometheus.Desc
	zoneLastEvent    *prometheus.Desc
}

func newSIASnapshotCollector() *siaSnapshotCollector {
	desc := func(name, help, unit string, labels []string) *prometheus.Desc {
		return prometheus.V2.NewDesc(name, help, prometheus.UnconstrainedLabels(labels), nil, prometheus.WithUnit(unit))
	}
	accountLabels := []string{"account"}
	zoneLabels := []string{"account", "partition", "group", "zone", "device", "device_name", "room", "device_kind", "device_events"}
	zoneAlarmLabels := append(append([]string(nil), zoneLabels...), "alarm_signal", "alarm_action")
	return &siaSnapshotCollector{
		accountOnline:    desc("ajax_account_online", "Whether the account is considered online based on last ping or event.", "", accountLabels),
		accountArmed:     desc("ajax_account_armed", "Whether the account is currently armed.", "", accountLabels),
		accountNightMode: desc("ajax_account_night_mode", "Whether Night mode is currently active for the account.", "", accountLabels),
		accountPartial:   desc("ajax_account_partially_armed", "Whether the account is currently partially armed.", "", accountLabels),
		accountAlarm:     desc("ajax_account_alarm_active", "Whether an alarm is currently active for the account.", "", accountLabels),
		accountTamper:    desc("ajax_account_tamper_active", "Whether tamper is currently active for the account.", "", accountLabels),
		accountTrouble:   desc("ajax_account_trouble_active", "Whether trouble is currently active for the account.", "", accountLabels),
		accountLastEvent: desc("ajax_account_last_event_timestamp_seconds", "Unix timestamp for the last received event per account.", "seconds", accountLabels),
		accountLastPing:  desc("ajax_account_last_ping_timestamp_seconds", "Unix timestamp for the last test/ping event per account.", "seconds", accountLabels),
		zoneAlarm:        desc("ajax_zone_alarm_active", "Whether an alarm is currently active for a zone/device.", "", zoneAlarmLabels),
		zoneAlarmLast:    desc("ajax_zone_alarm_last_event_timestamp_seconds", "Unix timestamp for the last alarm event per zone/device.", "seconds", zoneAlarmLabels),
		zoneTamper:       desc("ajax_zone_tamper_active", "Whether tamper is currently active for a zone/device.", "", zoneLabels),
		zoneTamperLast:   desc("ajax_zone_tamper_last_event_timestamp_seconds", "Unix timestamp for the last tamper or tamper restore event per zone/device.", "seconds", zoneLabels),
		zoneTrouble:      desc("ajax_zone_trouble_active", "Whether trouble is currently active for a zone/device.", "", zoneLabels),
		zoneLastEvent:    desc("ajax_zone_last_event_timestamp_seconds", "Unix timestamp for the last received event per zone/device.", "seconds", zoneLabels),
	}
}

func (c *siaSnapshotCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range []*prometheus.Desc{
		c.accountOnline,
		c.accountArmed,
		c.accountNightMode,
		c.accountPartial,
		c.accountAlarm,
		c.accountTamper,
		c.accountTrouble,
		c.accountLastEvent,
		c.accountLastPing,
		c.zoneAlarm,
		c.zoneAlarmLast,
		c.zoneTamper,
		c.zoneTamperLast,
		c.zoneTrouble,
		c.zoneLastEvent,
	} {
		ch <- desc
	}
}

func (c *siaSnapshotCollector) Collect(ch chan<- prometheus.Metric) {
	snapshot := c.snapshot.Load()
	if snapshot == nil {
		return
	}
	for _, account := range snapshot.Accounts {
		ch <- prometheus.MustNewConstMetric(c.accountOnline, prometheus.GaugeValue, boolFloat(account.Online), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountArmed, prometheus.GaugeValue, boolFloat(account.Armed), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountNightMode, prometheus.GaugeValue, boolFloat(account.NightMode), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountPartial, prometheus.GaugeValue, boolFloat(account.PartiallyArmed), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountAlarm, prometheus.GaugeValue, boolFloat(account.AlarmActive), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountTamper, prometheus.GaugeValue, boolFloat(account.TamperActive), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountTrouble, prometheus.GaugeValue, boolFloat(account.TroubleActive), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountLastEvent, prometheus.GaugeValue, timestamp(account.LastEventAt), account.Account)
		ch <- prometheus.MustNewConstMetric(c.accountLastPing, prometheus.GaugeValue, timestamp(account.LastPingAt), account.Account)
	}
	for _, zone := range snapshot.Zones {
		labels := zoneLabelValues(zone)
		ch <- prometheus.MustNewConstMetric(c.zoneTrouble, prometheus.GaugeValue, boolFloat(zone.TroubleActive), labels...)
		ch <- prometheus.MustNewConstMetric(c.zoneLastEvent, prometheus.GaugeValue, timestamp(zone.LastEventAt), labels...)

		alarmLabels := append(append([]string(nil), labels...), labelValue(zone.AlarmSignal, "none"), labelValue(zone.AlarmAction, "none"))
		ch <- prometheus.MustNewConstMetric(c.zoneAlarm, prometheus.GaugeValue, boolFloat(zone.AlarmActive), alarmLabels...)
		if !zone.AlarmStartedAt.IsZero() {
			ch <- prometheus.MustNewConstMetric(c.zoneAlarmLast, prometheus.GaugeValue, timestamp(zone.AlarmStartedAt), alarmLabels...)
		}

		ch <- prometheus.MustNewConstMetric(c.zoneTamper, prometheus.GaugeValue, boolFloat(zone.TamperActive), labels...)
		if zone.LastSignal == "tamper" {
			ch <- prometheus.MustNewConstMetric(c.zoneTamperLast, prometheus.GaugeValue, timestamp(zone.LastEventAt), labels...)
		}
	}
}

func New(reg prometheus.Registerer) *Metrics {
	reg.MustRegister(collectors.NewGoCollector(
		collectors.WithGoCollectorRuntimeMetrics(collectors.GoRuntimeMetricsRule{
			Matcher: schedulerRuntimeMetrics,
		}),
	))

	m := &Metrics{
		eventsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ajax_sia_events_total",
			Help: "Total SIA events received from Ajax hubs.",
		}, []string{"account", "event_code", "event_class", "parse_status"}),
		parseErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ajax_sia_parse_errors_total",
			Help: "Total SIA frames rejected or degraded by parse/validation reason.",
		}, []string{"reason"}),
		forwardTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ajax_sia_forward_total",
			Help: "Total SIA frame forward attempts to an upstream receiver.",
		}, []string{"target", "status"}),
		forwardDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "ajax_sia_forward_duration_seconds",
			Help:    "Duration of SIA frame forwarding attempts to an upstream receiver.",
			Unit:    "seconds",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"target", "status"}),
		siaSnapshot: newSIASnapshotCollector(),
		jeedomMessages: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ajax_jeedom_mqtt_messages_total",
			Help: "Total Jeedom MQTT messages received.",
		}),
		jeedomParseErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ajax_jeedom_mqtt_parse_errors_total",
			Help: "Total Jeedom MQTT messages that could not be parsed.",
		}),
		jeedomEmptyValues: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ajax_jeedom_empty_values_total",
			Help: "Total Jeedom MQTT messages with empty or null values.",
		}),
		jeedomSnapshot: newJeedomCollector(),
	}

	reg.MustRegister(
		m.eventsTotal,
		m.parseErrors,
		m.forwardTotal,
		m.forwardDuration,
		m.siaSnapshot,
		m.jeedomMessages,
		m.jeedomParseErrors,
		m.jeedomEmptyValues,
		m.jeedomSnapshot,
	)

	return m
}

func (m *Metrics) ObserveJeedomMessage() {
	m.jeedomMessages.Inc()
}

func (m *Metrics) ObserveJeedomParseError() {
	m.jeedomParseErrors.Inc()
}

func (m *Metrics) ObserveJeedomEmptyValue() {
	m.jeedomEmptyValues.Inc()
}

func (m *Metrics) ObserveEvent(evt event.Normalized) {
	status := labelValue(string(evt.ParseStatus), "unknown")
	account := labelValue(evt.Account, "unknown")
	code := labelValue(evt.EventCode, "unknown")
	class := labelValue(string(evt.EventClass), "unknown")
	if evt.ParseStatus != event.ParseStatusOK {
		account = "invalid"
		code = "invalid"
		class = "invalid"
	}
	m.eventsTotal.WithLabelValues(account, code, class, status).Inc()
	if evt.ParseStatus != event.ParseStatusOK {
		m.parseErrors.WithLabelValues(status).Inc()
	}
}

func (m *Metrics) ObserveForward(result forward.Result) {
	if !result.Enabled {
		return
	}
	status := labelValue(result.Status, "unknown")
	target := labelValue(result.Target, "unknown")
	m.forwardTotal.WithLabelValues(target, status).Inc()
	if result.Duration > 0 {
		m.forwardDuration.WithLabelValues(target, status).Observe(result.Duration.Seconds())
	}
}

func (m *Metrics) SetSnapshot(snapshot state.Snapshot) {
	copied := snapshot
	copied.Accounts = append([]state.Account(nil), snapshot.Accounts...)
	copied.Zones = append([]state.Zone(nil), snapshot.Zones...)
	m.siaSnapshot.snapshot.Store(&copied)
}

func zoneLabelValues(zone state.Zone) []string {
	device := zone.Device
	if device == "" {
		device = zone.Zone
	}
	return []string{
		labelValue(zone.Account, "unknown"),
		labelValue(zone.Partition, "unknown"),
		labelValue(zone.Group, "unknown"),
		labelValue(zone.Zone, "unknown"),
		labelValue(device, "unknown"),
		labelValue(zone.DeviceName, "unknown"),
		labelValue(zone.Room, "unknown"),
		labelValue(zone.Kind, "unknown"),
		labelValue(zone.DeviceEventsLabel, "unknown"),
	}
}

func boolFloat(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

func timestamp(value interface {
	Unix() int64
	IsZero() bool
}) float64 {
	if value.IsZero() {
		return 0
	}
	return float64(value.Unix())
}

func labelValue(value, fallback string) string {
	if value == "" {
		return fallback
	}
	if _, err := strconv.Atoi(value); err == nil {
		return value
	}
	return value
}
