package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/magicleo21/GoWBEM/src/gowbem"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"gopkg.in/yaml.v3"
)

var (
	hpIP          = flag.String("hp_ip", "", "HPE storage array management IP address")
	hpPort        = flag.Int("hp_port", 5989, "SMI-S WBEM HTTPS port")
	hpUser        = flag.String("hp_user", "", "SMI-S username on the storage array")
	hpPassword    = flag.String("hp_password", "", "SMI-S password on the storage array")
	hpNS          = flag.String("hp_namespace", "", "SMI-S namespace (auto-detect if empty)")
	tlsSkipVerify = flag.Bool("tls-skip-verify", true, "Skip TLS certificate verification (insecure)")
	listenPort    = flag.Int("port", 9101, "Exporter HTTP listen port")
	configFile    = flag.String("config", "", "Path to YAML configuration file")
)

// yamlConfig mirrors the CLI flags for YAML-based configuration.
type yamlConfig struct {
	HpIP          string `yaml:"hp_ip"`
	HpPort        int    `yaml:"hp_port"`
	HpUser        string `yaml:"hp_user"`
	HpPassword    string `yaml:"hp_password"`
	HpNamespace   string `yaml:"hp_namespace"`
	TlsSkipVerify *bool  `yaml:"tls_skip_verify"` // pointer to detect absent vs false
	Port          int    `yaml:"port"`
}

type classDef struct {
	Namespace string // WBEM namespace to query
	Class     string // CIM class name
	Prefix    string // Prometheus metric name prefix
}

// classes to discover: try TPD (vendor) first, fall back to CIM (standard)
var discoveryClasses = []classDef{
	// TPD vendor-specific classes (root/tpd)
	{Namespace: "root/tpd", Class: "TPD_StorageSystem", Prefix: "StorageSystem"},
	{Namespace: "root/tpd", Class: "TPD_ComputerSystem", Prefix: "ComputerSystem"},
	{Namespace: "root/tpd", Class: "TPD_NodeSystem", Prefix: "NodeSystem"},
	{Namespace: "root/tpd", Class: "TPD_DynamicStoragePool", Prefix: "StoragePool"},
	{Namespace: "root/tpd", Class: "TPD_DriveCage", Prefix: "PhysicalPackage"},
	{Namespace: "root/tpd", Class: "TPD_DiskDrive", Prefix: "PhysicalDiskDrive"},
	{Namespace: "root/tpd", Class: "TPD_IDEDrive", Prefix: "DiskDrive"},
	{Namespace: "root/tpd", Class: "TPD_CagePowerSupply", Prefix: "CagePowerSupply"},
	{Namespace: "root/tpd", Class: "TPD_NodePowerSupply", Prefix: "NodePowerSupply"},
	{Namespace: "root/tpd", Class: "TPD_Battery", Prefix: "Battery"},
	{Namespace: "root/tpd", Class: "TPD_Fan", Prefix: "Fan"},
	{Namespace: "root/tpd", Class: "TPD_PhysicalMemory", Prefix: "PhysicalMemory"},
	{Namespace: "root/tpd", Class: "TPD_SASPort", Prefix: "SASPort"},
	{Namespace: "root/tpd", Class: "TPD_FCPort", Prefix: "FCPort"},
	{Namespace: "root/tpd", Class: "TPD_EthernetPort", Prefix: "NetworkPort"},
	{Namespace: "root/tpd", Class: "TPD_PCICard", Prefix: "PCICard"},
	// Standard SMI-S classes (root/PG_Interop)
	{Namespace: "root/PG_Interop", Class: "CIM_StorageSystem", Prefix: "StorageSystem"},
	{Namespace: "root/PG_Interop", Class: "CIM_ComputerSystem", Prefix: "ComputerSystem"},
	{Namespace: "root/PG_Interop", Class: "CIM_StoragePool", Prefix: "StoragePool"},
	{Namespace: "root/PG_Interop", Class: "CIM_PhysicalPackage", Prefix: "PhysicalPackage"},
	{Namespace: "root/PG_Interop", Class: "CIM_PhysicalDiskDrive", Prefix: "PhysicalDiskDrive"},
	{Namespace: "root/PG_Interop", Class: "CIM_PowerSupply", Prefix: "PowerSupply"},
	{Namespace: "root/PG_Interop", Class: "CIM_Battery", Prefix: "Battery"},
	{Namespace: "root/PG_Interop", Class: "CIM_Fan", Prefix: "Fan"},
	{Namespace: "root/PG_Interop", Class: "CIM_DiskDrive", Prefix: "DiskDrive"},
	{Namespace: "root/PG_Interop", Class: "CIM_PhysicalMemory", Prefix: "PhysicalMemory"},
	{Namespace: "root/PG_Interop", Class: "CIM_SASPort", Prefix: "SASPort"},
	{Namespace: "root/PG_Interop", Class: "CIM_FCPort", Prefix: "FCPort"},
	{Namespace: "root/PG_Interop", Class: "CIM_NetworkPort", Prefix: "NetworkPort"},
	{Namespace: "root/PG_Interop", Class: "CIM_PCICard", Prefix: "PCICard"},
}

// storagePoolDefs holds the candidate class definitions used to collect
// storage pool metrics. TPD (vendor) is tried first, then CIM (standard).
var storagePoolDefs = []classDef{
	{Namespace: "root/tpd", Class: "TPD_DynamicStoragePool", Prefix: "StoragePool"},
	{Namespace: "root/PG_Interop", Class: "CIM_StoragePool", Prefix: "StoragePool"},
}

var activeClasses []classDef

// probeClass is the class definition used to validate the WBEM connection on
// each scrape. It is chosen at startup from activeClasses (a class known to
// have instances), avoiding the previous hardcoded CIM_ComputerSystem which
// may not exist in the configured namespace.
var probeClass *classDef

const (
	scrapeTimeout = 30 * time.Second
	scrapeWorkers = 4
	// minScrapeInterval caps how often a real CIM collection may start.
	// Requests inside the window replay the previous result instead of
	// hammering the array. Normal Prometheus/Zabbix intervals (30s+) never
	// hit this limit; it only protects against misconfigured fast scrapers.
	minScrapeInterval = 5 * time.Second
)

const (
	httpReadHeaderTimeout = 5 * time.Second
	httpReadTimeout       = 10 * time.Second
	httpWriteTimeout      = 60 * time.Second // must exceed scrapeTimeout
	httpIdleTimeout       = 60 * time.Second
)

var hardwareProps = []string{"HealthState", "OperationalStatus", "DeviceID", "ElementName", "Tag", "SerialNumber", "RemainingCapacity", "Voltage"}
var poolProps = []string{"ElementName", "HealthState", "OperationalStatus", "TotalManagedSpace", "RemainingManagedSpace", "SubscribedCapacity", "DeviceID", "SerialNumber"}

// enumJob is one CIM enumeration. seq preserves the original activeClasses
// order when results are assembled, which keeps tag dedup deterministic.
type enumJob struct {
	seq    int
	cd     classDef
	isPool bool
}

type enumResult struct {
	seq    int
	cd     classDef
	insts  []gowbem.ValueNamedInstance
	err    error
	isPool bool
}

// scrapeFlight lets concurrent scrapes share one in-flight collection. Metric
// values are immutable, so followers can replay the leader's result safely.
type scrapeFlight struct {
	done    chan struct{}
	metrics []prometheus.Metric
}

// wbemWorker owns its connection: namespace switching on a WBEM connection is
// not concurrency-safe, so each worker gets a separate one.
type wbemWorker struct {
	conn *gowbem.WBEMConnection
}

type HP3PARCollector struct {
	workers    []*wbemWorker
	descCache  map[string]*prometheus.Desc
	mu         sync.Mutex // guards flight, lastScrape and cache
	flight     *scrapeFlight
	lastScrape time.Time
	cache      []prometheus.Metric
}

func newHP3PARCollector() *HP3PARCollector {
	c := &HP3PARCollector{
		descCache: make(map[string]*prometheus.Desc),
		workers:   make([]*wbemWorker, scrapeWorkers),
	}
	c.buildDescs()
	for i := range c.workers {
		conn, err := newConn(*hpIP, *hpPort, *hpUser, *hpPassword, *hpNS)
		if err != nil {
			log.Fatalf("worker connection: %v", err)
		}
		c.workers[i] = &wbemWorker{conn: conn}
	}
	return c
}

func getProperty(inst *gowbem.ValueNamedInstance, name string) string {
	if inst == nil || inst.Instance == nil {
		return ""
	}
	for _, p := range inst.Instance.Property {
		if p.Name == name && p.Value != nil {
			return p.Value.Value
		}
	}
	// Some providers return scalar values via PropertyArray with a single entry.
	for _, pa := range inst.Instance.PropertyArray {
		if pa.Name == name && pa.ValueArray != nil && len(pa.ValueArray.Value) > 0 {
			return pa.ValueArray.Value[0].Value
		}
	}
	return ""
}

func getPropertyArray(inst *gowbem.ValueNamedInstance, name string) []string {
	if inst == nil || inst.Instance == nil {
		return nil
	}
	for _, pa := range inst.Instance.PropertyArray {
		if pa.Name == name && pa.ValueArray != nil {
			vals := make([]string, 0, len(pa.ValueArray.Value))
			for _, v := range pa.ValueArray.Value {
				vals = append(vals, v.Value)
			}
			return vals
		}
	}
	// Fallback: a single-valued PROPERTY may carry the same logical value.
	if v := getProperty(inst, name); v != "" {
		return []string{v}
	}
	return nil
}

// generateCandidateTag picks the first non-empty CIM property from a
// priority-ordered list. DeviceID is the CIM key (guaranteed unique per
// class); Name, Tag, ElementName and SerialNumber serve as fallbacks.
func generateCandidateTag(inst *gowbem.ValueNamedInstance) string {
	for _, f := range []string{"DeviceID", "Name", "Tag", "ElementName", "SerialNumber"} {
		if v := getProperty(inst, f); v != "" {
			return sanitizeLabelValue(v)
		}
	}
	return ""
}

// tagDeduper assigns unique tags within one metric prefix, possibly across
// multiple CIM classes (e.g. TPD_StorageSystem and CIM_StorageSystem both map
// to the "StorageSystem" prefix). Tags must be unique per prefix across ALL
// classes sharing it; otherwise two classes reporting the same array produce
// identical name+label samples and Prometheus rejects the whole scrape.
type tagDeduper struct {
	seen   map[string]int // tag -> 0 (used plain) or next suffix index to try
	emptyN int            // counter for empty candidates: unknown_0, unknown_1, …
}

func newTagDeduper() *tagDeduper {
	return &tagDeduper{seen: make(map[string]int)}
}

// apply resolves one batch of candidate tags into unique tags. The first
// occurrence of a candidate keeps its plain value; later occurrences get
// _1, _2 … suffixes, skipping values already taken by other candidates.
func (d *tagDeduper) apply(candidates []string) []string {
	tags := make([]string, len(candidates))
	for i, c := range candidates {
		if c == "" {
			tags[i] = fmt.Sprintf("unknown_%d", d.emptyN)
			d.emptyN++
			continue
		}
		if _, taken := d.seen[c]; !taken {
			tags[i] = c
			d.seen[c] = 0
			continue
		}
		for {
			d.seen[c]++
			t := fmt.Sprintf("%s_%d", c, d.seen[c])
			if _, taken := d.seen[t]; !taken {
				tags[i] = t
				d.seen[t] = 0
				break
			}
		}
	}
	return tags
}

// deduplicateTags resolves duplicate candidate tags within a single batch
// so that every tag in the result slice is unique.
func deduplicateTags(candidates []string) []string {
	return newTagDeduper().apply(candidates)
}

// sanitizeLabelValue makes a string safe to use as a Prometheus label value:
// it collapses runs of whitespace into single underscores and strips
// characters that are problematic in metric output.
func sanitizeLabelValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(v))
	prevSpace := false
	for _, r := range v {
		switch r {
		case ' ', '\t', '\n', '\r':
			if !prevSpace {
				b.WriteByte('_')
				prevSpace = true
			}
		case '"', '\\':
			// dropped: Prometheus escapes these, but stripping avoids confusion
		default:
			b.WriteRune(r)
			prevSpace = false
		}
	}
	return b.String()
}

func parseFloat(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

// pickOperationalStatus selects the most informative value from a CIM
// OperationalStatus array. CIM allows multiple concurrent states; we report
// the first non-OK state (OK == 2) so that degraded/error conditions are
// surfaced instead of being masked by a leading OK. If every entry is OK,
// OK itself is reported.
func pickOperationalStatus(values []string) (float64, bool) {
	if len(values) == 0 {
		return 0, false
	}
	var firstOK float64
	haveFirst := false
	for _, v := range values {
		f, ok := parseFloat(v)
		if !ok {
			continue
		}
		if !haveFirst {
			firstOK = f
			haveFirst = true
		}
		if f != 2 { // 2 == OK in CIM OperationalStatus
			return f, true
		}
	}
	if haveFirst {
		return firstOK, true
	}
	return 0, false
}

var upDesc = prometheus.NewDesc("hpe_up", "Exporter connection status to storage array (1=up, 0=down)", []string{"target"}, nil)

// buildDescs materializes descriptors once at construction time. Collect only
// reads the map, so concurrent scrapes cannot race on it.
func (c *HP3PARCollector) buildDescs() {
	for _, cd := range activeClasses {
		healthKey := fmt.Sprintf("hpe_%s_health", cd.Prefix)
		if c.descCache[healthKey] == nil {
			c.descCache[healthKey] = prometheus.NewDesc(healthKey, "Health State of "+cd.Prefix, []string{"tag"}, nil)
		}
		operKey := fmt.Sprintf("hpe_%s_oper", cd.Prefix)
		if c.descCache[operKey] == nil {
			c.descCache[operKey] = prometheus.NewDesc(operKey, "Operational Status of "+cd.Prefix, []string{"tag"}, nil)
		}
		infoKey := fmt.Sprintf("hpe_%s_info", cd.Prefix)
		if c.descCache[infoKey] == nil {
			c.descCache[infoKey] = prometheus.NewDesc(infoKey, "Metadata for "+cd.Prefix, []string{"tag", "element_name", "serial"}, nil)
		}
	}

	poolDescs := map[string]string{
		"hpe_StoragePool_total_capacity_bytes":      "Total Managed Space",
		"hpe_StoragePool_free_capacity_bytes":       "Free Managed Space",
		"hpe_StoragePool_subscribed_capacity_bytes": "Subscribed Capacity",
		"hpe_StoragePool_usage_percent":             "Usage Percentage",
		"hpe_StoragePool_overprv_ratio":             "Overprovisioning Ratio",
		"hpe_Battery_capacity":                      "Battery Remaining Capacity",
		"hpe_Battery_voltage":                       "Battery Voltage",
	}
	for name, help := range poolDescs {
		c.descCache[name] = prometheus.NewDesc(name, help, []string{"tag"}, nil)
	}
	for _, suffix := range []string{"health", "oper"} {
		key := fmt.Sprintf("hpe_StoragePool_%s", suffix)
		if c.descCache[key] == nil {
			c.descCache[key] = prometheus.NewDesc(key, "Storage Pool "+suffix, []string{"tag"}, nil)
		}
	}
	if c.descCache["hpe_StoragePool_info"] == nil {
		c.descCache["hpe_StoragePool_info"] = prometheus.NewDesc("hpe_StoragePool_info", "Storage Pool Metadata", []string{"tag", "element_name", "serial"}, nil)
	}
}

func (c *HP3PARCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range c.descCache {
		ch <- d
	}
	ch <- upDesc
}

// acquireScrape decides how one Collect call is served, under a single lock:
//   - replay: cached metrics from a recent scrape (rate-limit path)
//   - leader=false with a flight: follower waiting on an in-flight collection
//   - leader=true: this call starts a fresh collection
func (c *HP3PARCollector) acquireScrape() (f *scrapeFlight, replay []prometheus.Metric, leader bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if f = c.flight; f != nil {
		return f, nil, false
	}
	// Frequent sequential scrapes replay the last successful result rather
	// than issuing another round of CIM enumerations. Normal Prometheus and
	// Zabbix intervals (30s+) never hit this window.
	if len(c.cache) > 0 && withinScrapeWindow(c.lastScrape) {
		return nil, c.cache, false
	}
	c.lastScrape = time.Now()
	f = &scrapeFlight{done: make(chan struct{})}
	c.flight = f
	return f, nil, true
}

func (c *HP3PARCollector) Collect(ch chan<- prometheus.Metric) {
	f, replay, leader := c.acquireScrape()
	if replay != nil {
		for _, m := range replay {
			ch <- m
		}
		return
	}
	if !leader {
		<-f.done
		for _, m := range f.metrics {
			ch <- m
		}
		return
	}

	func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("scrape panic recovered: %v", rec)
				f.metrics = nil
			}
			c.mu.Lock()
			if len(f.metrics) > 0 {
				c.cache = f.metrics
			}
			if c.flight == f {
				c.flight = nil
			}
			close(f.done)
			c.mu.Unlock()
		}()
		f.metrics = c.collectOnce()
	}()

	for _, m := range f.metrics {
		ch <- m
	}
}

func buildScrapeJobs() []enumJob {
	jobs := make([]enumJob, 0, len(activeClasses)+1)
	for _, cd := range activeClasses {
		if cd.Prefix == "StoragePool" {
			continue // pool metrics are emitted once from storagePoolDefs
		}
		jobs = append(jobs, enumJob{seq: len(jobs), cd: cd})
	}
	jobs = append(jobs, enumJob{seq: len(jobs), isPool: true})
	return jobs
}

func (c *HP3PARCollector) collectOnce() []prometheus.Metric {
	ctx, cancel := context.WithTimeout(context.Background(), scrapeTimeout)
	defer cancel()

	jobs := buildScrapeJobs()
	jobCh := make(chan enumJob)
	results := make(chan enumResult, len(jobs))

	n := scrapeWorkers
	if len(jobs) < n {
		n = len(jobs)
	}
	if n < 1 {
		n = 1
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		w := c.workers[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				insts, err := w.enumerate(ctx, job)
				select {
				case results <- enumResult{seq: job.seq, cd: job.cd, insts: insts, err: err, isPool: job.isPool}:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	go func() {
		defer close(jobCh)
		for _, job := range jobs {
			select {
			case jobCh <- job:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	return c.assemble(waitResults(ctx, results, len(jobs)))
}

func waitResults(ctx context.Context, results <-chan enumResult, n int) []enumResult {
	collected := make([]enumResult, n)
	got := 0
	for got < n {
		select {
		case r, ok := <-results:
			if !ok {
				return collected
			}
			collected[r.seq] = r
			got++
		case <-ctx.Done():
			log.Printf("scrape timed out after %s; emitting partial metrics", scrapeTimeout)
			return collected
		}
	}
	return collected
}

func (w *wbemWorker) enumerate(ctx context.Context, job enumJob) ([]gowbem.ValueNamedInstance, error) {
	if job.isPool {
		var lastErr error
		for _, cd := range storagePoolDefs {
			insts, err := w.enumOne(ctx, cd, poolProps)
			if err != nil {
				lastErr = err
				continue
			}
			if len(insts) > 0 {
				return insts, nil // first class with instances wins, as before
			}
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, nil
	}
	return w.enumOne(ctx, job.cd, hardwareProps)
}

func (w *wbemWorker) enumOne(ctx context.Context, cd classDef, props []string) ([]gowbem.ValueNamedInstance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w.conn.SetContext(ctx)
	defer w.conn.ClearContext()
	w.conn.SetNamespace(cd.Namespace)
	return w.conn.EnumerateInstances(&gowbem.ClassName{Name: cd.Class}, true, false, props)
}

// assemble rebuilds metrics in the original class order. Tag dedup stays a
// single serial pass so cross-class suffixing remains identical to before.
func (c *HP3PARCollector) assemble(results []enumResult) []prometheus.Metric {
	anySuccess := false
	for _, r := range results {
		if r.err == nil {
			anySuccess = true
			break
		}
	}
	up := 0.0
	if anySuccess {
		up = 1.0
	}
	metrics := []prometheus.Metric{
		prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, up, *hpIP),
	}
	if !anySuccess {
		return metrics
	}

	dedupByPrefix := make(map[string]*tagDeduper)
	for _, r := range results {
		if r.err != nil || len(r.insts) == 0 {
			continue
		}
		if r.isPool {
			metrics = append(metrics, c.poolMetrics(r.insts)...)
		} else {
			metrics = append(metrics, c.hardwareMetrics(r.cd, r.insts, dedupByPrefix)...)
		}
	}
	return metrics
}

func (c *HP3PARCollector) hardwareMetrics(cd classDef, insts []gowbem.ValueNamedInstance, dedupByPrefix map[string]*tagDeduper) []prometheus.Metric {
	healthDesc := c.descCache[fmt.Sprintf("hpe_%s_health", cd.Prefix)]
	operDesc := c.descCache[fmt.Sprintf("hpe_%s_oper", cd.Prefix)]
	infoDesc := c.descCache[fmt.Sprintf("hpe_%s_info", cd.Prefix)]

	candidates := make([]string, len(insts))
	for i := range insts {
		candidates[i] = generateCandidateTag(&insts[i])
	}
	deduper := dedupByPrefix[cd.Prefix]
	if deduper == nil {
		deduper = newTagDeduper()
		dedupByPrefix[cd.Prefix] = deduper
	}
	tags := deduper.apply(candidates)

	var metrics []prometheus.Metric
	for i, tag := range tags {
		inst := &insts[i]
		if v := getProperty(inst, "HealthState"); v != "" {
			if f, ok := parseFloat(v); ok && healthDesc != nil {
				metrics = append(metrics, prometheus.MustNewConstMetric(healthDesc, prometheus.GaugeValue, f, tag))
			}
		}
		if opArr := getPropertyArray(inst, "OperationalStatus"); len(opArr) > 0 {
			if f, ok := pickOperationalStatus(opArr); ok && operDesc != nil {
				metrics = append(metrics, prometheus.MustNewConstMetric(operDesc, prometheus.GaugeValue, f, tag))
			}
		}
		if cd.Prefix == "Battery" {
			if v := getProperty(inst, "RemainingCapacity"); v != "" {
				if f, ok := parseFloat(v); ok {
					if d := c.descCache["hpe_Battery_capacity"]; d != nil {
						metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, f, tag))
					}
				}
			}
			if v := getProperty(inst, "Voltage"); v != "" {
				if f, ok := parseFloat(v); ok {
					if d := c.descCache["hpe_Battery_voltage"]; d != nil {
						metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, f, tag))
					}
				}
			}
		}
		if infoDesc != nil {
			elem := sanitizeLabelValue(getProperty(inst, "ElementName"))
			ser := sanitizeLabelValue(getProperty(inst, "SerialNumber"))
			metrics = append(metrics, prometheus.MustNewConstMetric(infoDesc, prometheus.GaugeValue, 1, tag, elem, ser))
		}
	}
	return metrics
}

func (c *HP3PARCollector) poolMetrics(insts []gowbem.ValueNamedInstance) []prometheus.Metric {
	candidates := make([]string, len(insts))
	for i := range insts {
		candidates[i] = generateCandidateTag(&insts[i])
	}
	tags := deduplicateTags(candidates)

	var metrics []prometheus.Metric
	for i, tag := range tags {
		inst := &insts[i]
		if v := getProperty(inst, "HealthState"); v != "" {
			if f, ok := parseFloat(v); ok {
				if d := c.descCache["hpe_StoragePool_health"]; d != nil {
					metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, f, tag))
				}
			}
		}
		if opArr := getPropertyArray(inst, "OperationalStatus"); len(opArr) > 0 {
			if f, ok := pickOperationalStatus(opArr); ok {
				if d := c.descCache["hpe_StoragePool_oper"]; d != nil {
					metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, f, tag))
				}
			}
		}
		total, hasTotal := parseFloat(getProperty(inst, "TotalManagedSpace"))
		free, hasFree := parseFloat(getProperty(inst, "RemainingManagedSpace"))
		sub, hasSub := parseFloat(getProperty(inst, "SubscribedCapacity"))
		if hasTotal {
			if d := c.descCache["hpe_StoragePool_total_capacity_bytes"]; d != nil {
				metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, total, tag))
			}
		}
		if hasFree {
			if d := c.descCache["hpe_StoragePool_free_capacity_bytes"]; d != nil {
				metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, free, tag))
			}
		}
		if hasSub {
			if d := c.descCache["hpe_StoragePool_subscribed_capacity_bytes"]; d != nil {
				metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, sub, tag))
			}
		}
		if hasTotal && total > 0 {
			if hasFree {
				pct := (total - free) / total * 100
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				if d := c.descCache["hpe_StoragePool_usage_percent"]; d != nil {
					metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, pct, tag))
				}
			}
			if hasSub {
				if d := c.descCache["hpe_StoragePool_overprv_ratio"]; d != nil {
					metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, sub/total, tag))
				}
			}
		}
		if d := c.descCache["hpe_StoragePool_info"]; d != nil {
			elem := sanitizeLabelValue(getProperty(inst, "ElementName"))
			ser := sanitizeLabelValue(getProperty(inst, "SerialNumber"))
			metrics = append(metrics, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, 1, tag, elem, ser))
		}
	}
	return metrics
}

func newConn(ip string, port int, user, password, namespace string) (*gowbem.WBEMConnection, error) {
	ns := namespace
	if ns == "" {
		ns = "root/PG_Interop"
	}
	u := &url.URL{
		Scheme: "https",
		Host:   fmt.Sprintf("%s:%d", ip, port),
		User:   url.UserPassword(user, password),
		Path:   "/" + ns,
	}
	conn, err := gowbem.NewWBEMConn(u.String())
	if err != nil {
		return nil, fmt.Errorf("create connection: %w", err)
	}
	conn.SetHttpTimeout(50 * time.Second)
	if !*tlsSkipVerify {
		conn.SetTLSInsecureSkipVerify(false)
		log.Print("TLS certificate verification enabled")
	}
	return conn, nil
}

// classExists reports whether a CIM class has at least one instance in the
// given namespace. It temporarily switches the connection namespace and
// restores it afterwards.
func classExists(conn *gowbem.WBEMConnection, namespace, class string) (int, error) {
	origNS := conn.GetNamespace()
	conn.SetNamespace(namespace)
	insts, err := conn.EnumerateInstanceNames(&gowbem.ClassName{Name: class})
	conn.SetNamespace(origNS)
	if err != nil {
		return 0, err
	}
	return len(insts), nil
}

func discoverActiveClasses(conn *gowbem.WBEMConnection) []classDef {
	var active []classDef
	seen := make(map[string]bool)

	for _, cd := range discoveryClasses {
		key := cd.Namespace + "|" + cd.Class
		if seen[key] {
			continue
		}
		seen[key] = true

		count, err := classExists(conn, cd.Namespace, cd.Class)
		if err != nil {
			continue
		}
		if count == 0 {
			continue
		}
		log.Printf("discovered: %s/%s (%d instances) → metric prefix: %s", cd.Namespace, cd.Class, count, cd.Prefix)
		active = append(active, cd)
	}

	if len(active) == 0 {
		log.Fatal("no CIM classes found with instances in any namespace")
	}
	return active
}

// chooseProbeClass picks a class to validate the connection on each scrape.
// It prefers a non-StoragePool class (so the probe is cheap and stable) and
// falls back to the first active class otherwise.
func chooseProbeClass(active []classDef) *classDef {
	for i := range active {
		if active[i].Prefix != "StoragePool" {
			return &active[i]
		}
	}
	if len(active) > 0 {
		return &active[0]
	}
	return nil
}

func initExporter(conn *gowbem.WBEMConnection) {
	if *hpNS != "" {
		// User specified a namespace: discover which predefined classes have
		// instances there, rather than only accepting root/tpd or
		// root/PG_Interop. This honors the README guidance that --hp_namespace
		// may point at any SMI-S interop namespace.
		log.Printf("using namespace: %s (discovering classes)", *hpNS)
		activeClasses = discoverClassesInNamespace(conn, *hpNS)
	} else {
		// Auto-detect across all known namespaces.
		log.Printf("auto-discovering available CIM classes...")
		activeClasses = discoverActiveClasses(conn)
	}

	probeClass = chooseProbeClass(activeClasses)

	log.Printf("active classes: %d", len(activeClasses))
	for _, cd := range activeClasses {
		log.Printf("  %s/%s → hpe_%s_*", cd.Namespace, cd.Class, cd.Prefix)
	}
	if probeClass != nil {
		log.Printf("probe class: %s/%s", probeClass.Namespace, probeClass.Class)
	}
}

// discoverClassesInNamespace enumerates the predefined discoveryClasses that
// are bound to the given namespace, keeping only those that have instances.
// If none of the predefined classes match the namespace, every predefined
// class is still probed in that namespace as a best effort.
func discoverClassesInNamespace(conn *gowbem.WBEMConnection, namespace string) []classDef {
	var active []classDef
	seen := make(map[string]bool)
	matched := false

	for _, cd := range discoveryClasses {
		if cd.Namespace != namespace {
			continue
		}
		matched = true
		key := cd.Namespace + "|" + cd.Class
		if seen[key] {
			continue
		}
		seen[key] = true
		count, err := classExists(conn, cd.Namespace, cd.Class)
		if err != nil || count == 0 {
			continue
		}
		log.Printf("discovered: %s/%s (%d instances) → metric prefix: %s", cd.Namespace, cd.Class, count, cd.Prefix)
		active = append(active, cd)
	}

	if !matched {
		// Namespace is not one of the predefined ones; probe every predefined
		// class definition there as a best-effort discovery.
		log.Printf("namespace %s is not predefined; probing all class definitions", namespace)
		for _, cd := range discoveryClasses {
			probe := classDef{Namespace: namespace, Class: cd.Class, Prefix: cd.Prefix}
			key := probe.Namespace + "|" + probe.Class
			if seen[key] {
				continue
			}
			seen[key] = true
			count, err := classExists(conn, probe.Namespace, probe.Class)
			if err != nil || count == 0 {
				continue
			}
			log.Printf("discovered: %s/%s (%d instances) → metric prefix: %s", probe.Namespace, probe.Class, count, probe.Prefix)
			active = append(active, probe)
		}
	}

	if len(active) == 0 {
		log.Fatalf("no CIM classes found with instances in namespace %s", namespace)
	}
	return active
}

// loadConfigFromYAML reads a YAML config file and applies its values to the
// corresponding flags, but only for flags that were NOT explicitly set on the
// command line. This gives CLI flags priority over the config file.
func loadConfigFromYAML(path string) {
	// Record which flags were explicitly set via CLI.
	cliSet := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		if f.Name != "config" {
			cliSet[f.Name] = true
		}
	})

	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("read config: %v", err)
	}
	var cfg yamlConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		log.Fatalf("parse config: %v", err)
	}

	if cfg.HpIP != "" && !cliSet["hp_ip"] {
		flag.Set("hp_ip", cfg.HpIP)
	}
	if cfg.HpPort != 0 && !cliSet["hp_port"] {
		flag.Set("hp_port", strconv.Itoa(cfg.HpPort))
	}
	if cfg.HpUser != "" && !cliSet["hp_user"] {
		flag.Set("hp_user", cfg.HpUser)
	}
	if cfg.HpPassword != "" && !cliSet["hp_password"] {
		flag.Set("hp_password", cfg.HpPassword)
	}
	if cfg.HpNamespace != "" && !cliSet["hp_namespace"] {
		flag.Set("hp_namespace", cfg.HpNamespace)
	}
	if cfg.TlsSkipVerify != nil && !cliSet["tls-skip-verify"] {
		flag.Set("tls-skip-verify", strconv.FormatBool(*cfg.TlsSkipVerify))
	}
	if cfg.Port != 0 && !cliSet["port"] {
		flag.Set("port", strconv.Itoa(cfg.Port))
	}
}

// withinScrapeWindow reports whether a scrape started recently enough that
// another real collection should be suppressed in favor of cached metrics.
func withinScrapeWindow(last time.Time) bool {
	return !last.IsZero() && time.Since(last) < minScrapeInterval
}

func newMetricsServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout, // > scrapeTimeout, so slow scrapes are not truncated
		IdleTimeout:       httpIdleTimeout,
	}
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	flag.Parse()

	if *configFile != "" {
		loadConfigFromYAML(*configFile)
	}

	if *hpIP == "" || *hpUser == "" || *hpPassword == "" {
		log.Fatal("--hp_ip, --hp_user, --hp_password are required")
	}

	conn, err := newConn(*hpIP, *hpPort, *hpUser, *hpPassword, *hpNS)
	if err != nil {
		log.Fatalf("SMI-S connection failed: %v", err)
	}

	initExporter(conn)

	registry := prometheus.NewRegistry()
	collector := newHP3PARCollector()
	registry.MustRegister(collector)

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{
		ErrorLog:      log.New(os.Stderr, "", log.LstdFlags),
		ErrorHandling: promhttp.ContinueOnError,
	}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	srv := newMetricsServer(fmt.Sprintf(":%d", *listenPort), mux)

	go func() {
		log.Printf("listening on :%d", *listenPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig

	log.Println("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("graceful shutdown failed: %v", err)
	}
}
