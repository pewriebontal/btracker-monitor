package main

import (
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"
	_ "github.com/mattn/go-sqlite3"
)

type StatSummary struct {
	Period        string    `json:"period"`
	ServerAddress string    `json:"server_address"`
	AvgPeers      float64   `json:"avg_peers"`
	MaxPeers      int       `json:"max_peers"`
	MinPeers      int       `json:"min_peers"`
	AvgSeeds      float64   `json:"avg_seeds"`
	MaxSeeds      int       `json:"max_seeds"`
	MinSeeds      int       `json:"min_seeds"`
	AvgTorrents   float64   `json:"avg_torrents"`
	MaxTorrents   int       `json:"max_torrents"`
	MinTorrents   int       `json:"min_torrents"`
	Samples       int       `json:"samples"`
	GeoLocation   GeoIPInfo `json:"geo_location"`
}

type GeoIPInfo struct {
	Status      string  `json:"status"`
	Country     string  `json:"country"`
	CountryCode string  `json:"countryCode"`
	RegionName  string  `json:"regionName"`
	City        string  `json:"city"`
	Zip         string  `json:"zip"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	Timezone    string  `json:"timezone"`
	ISP         string  `json:"isp"`
	Org         string  `json:"org"`
	AS          string  `json:"as"`
	Query       string  `json:"query"`
}

type StatRecord struct {
	ID            int             `json:"id"`
	ServerAddress string          `json:"server_address"`
	Timestamp     time.Time       `json:"timestamp"`
	StatsData     json.RawMessage `json:"stats_data"`
	GeoLocation   GeoIPInfo       `json:"geo_location"`
}

type RenewCount struct {
	Interval string `xml:"interval,attr" json:"interval"`
	Value    int64  `xml:",chardata" json:"count"`
}

type ErrorCount struct {
	Code  string `xml:"code,attr" json:"code"`
	Value int    `xml:",chardata" json:"count"`
}

type MutexStall struct {
	Count int `xml:"count" json:"count"`
}

type DebugStats struct {
	Renew      []RenewCount `xml:"renew>count" json:"renew"`
	HttpError  []ErrorCount `xml:"http_error>count" json:"http_error"`
	MutexStall MutexStall   `xml:"mutex_stall" json:"mutex_stall"`
}

type OpentrackerStats struct {
	XMLName   xml.Name `xml:"stats" json:"-"`
	TrackerID string   `xml:"tracker_id" json:"tracker_id"`
	Version   string   `xml:"version" json:"version"`
	Uptime    int      `xml:"uptime" json:"uptime"`
	Torrents  struct {
		CountMutex    int `xml:"count_mutex" json:"count_mutex"`
		CountIterator int `xml:"count_iterator" json:"count_iterator"`
	} `xml:"torrents" json:"torrents"`
	Peers struct {
		Count int `xml:"count" json:"count"`
	} `xml:"peers" json:"peers"`
	Seeds struct {
		Count int `xml:"count" json:"count"`
	} `xml:"seeds" json:"seeds"`
	Completed struct {
		Count int `xml:"count" json:"count"`
	} `xml:"completed" json:"completed"`
	Connections struct {
		TCP struct {
			Accept   int `xml:"accept" json:"accept"`
			Announce int `xml:"announce" json:"announce"`
			Scrape   int `xml:"scrape" json:"scrape"`
		} `xml:"tcp" json:"tcp"`
		UDP struct {
			Overall  int64 `xml:"overall" json:"overall"`
			Connect  int   `xml:"connect" json:"connect"`
			Announce int   `xml:"announce" json:"announce"`
			Scrape   int   `xml:"scrape" json:"scrape"`
			Mismatch int   `xml:"missmatch" json:"mismatch"`
		} `xml:"udp" json:"udp"`
	} `xml:"connections" json:"connections"`
	Debug DebugStats `xml:"debug" json:"debug"`
}

var db *sql.DB
var geoCache = make(map[string]GeoIPInfo)
var cacheMutex = &sync.RWMutex{}

func main() {
	log.Println("Attempting to load configuration from .env file...")
	if err := godotenv.Load(); err != nil {
		log.Println("No .env file found, proceeding with system environment variables.")
	} else {
		log.Println("Successfully loaded configuration from .env file.")
	}
	initialServers := loadServerConfig()
	if len(initialServers) == 0 {
		log.Fatal("No servers configured.")
	}
	finalServerList := resolveAndExpandServers(initialServers)
	if len(finalServerList) == 0 {
		log.Fatal("No servers could be resolved.")
	}
	log.Printf("Resolved to %d unique IP endpoints for monitoring: %v", len(finalServerList), finalServerList)
	scrapeInterval := loadScrapeInterval()
	log.Printf("Scraping data every %v", scrapeInterval)
	var err error
	dbPath := os.Getenv("DATABASE_PATH")
	if dbPath == "" {
		dbPath = "tracker_stats.db"
	}
	db, err = initDB(dbPath)
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer db.Close()
	go runScraper(finalServerList, scrapeInterval)
	startAPIServer()
}

func enableCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	}
}

func startAPIServer() {
	http.HandleFunc("/api/v1/stats", enableCORS(statsHandler))
	http.HandleFunc("/api/v1/summary/", enableCORS(summaryHandler))
	apiPort := os.Getenv("API_PORT")
	if apiPort == "" {
		apiPort = "8080"
	}
	log.Printf("Starting public API server on :%s", apiPort)
	if err := http.ListenAndServe(":"+apiPort, nil); err != nil {
		log.Fatalf("API server failed: %v", err)
	}
}

func summaryHandler(w http.ResponseWriter, r *http.Request) {
	periodType := strings.TrimPrefix(r.URL.Path, "/api/v1/summary/")
	var dateFormat string
	switch periodType {
	case "daily":
		dateFormat = "%Y-%m-%d"
	case "weekly":
		dateFormat = "%Y-%W"
	case "monthly":
		dateFormat = "%Y-%m"
	case "yearly":
		dateFormat = "%Y"
	default:
		http.Error(w, "Invalid summary period. Use daily, weekly, monthly, or yearly.", http.StatusBadRequest)
		return
	}
	query := fmt.Sprintf(`
        SELECT
            strftime('%s', timestamp) as period,
            server_address,
            AVG(json_extract(stats_data, '$.peers.count')),
            MAX(json_extract(stats_data, '$.peers.count')),
            MIN(json_extract(stats_data, '$.peers.count')),
            AVG(json_extract(stats_data, '$.seeds.count')),
            MAX(json_extract(stats_data, '$.seeds.count')),
            MIN(json_extract(stats_data, '$.seeds.count')),
            AVG(json_extract(stats_data, '$.torrents.count_iterator')),
            MAX(json_extract(stats_data, '$.torrents.count_iterator')),
            MIN(json_extract(stats_data, '$.torrents.count_iterator')),
            COUNT(id) as samples,
            MIN(geo_location_data)
        FROM stats
    `, dateFormat)
	args := []interface{}{}
	whereClauses := []string{"1=1"}
	if server := r.URL.Query().Get("server"); server != "" {
		whereClauses = append(whereClauses, "server_address = ?")
		args = append(args, server)
	}
	query += " WHERE " + strings.Join(whereClauses, " AND ")
	query += fmt.Sprintf(" GROUP BY period, server_address ORDER BY period DESC, server_address")
	rows, err := db.Query(query, args...)
	if err != nil {
		http.Error(w, "Database query failed", http.StatusInternalServerError)
		log.Printf("API summary query failed: %v", err)
		return
	}
	defer rows.Close()
	var results []StatSummary
	for rows.Next() {
		var summary StatSummary
		var rawGeoData sql.NullString
		if err := rows.Scan(
			&summary.Period, &summary.ServerAddress,
			&summary.AvgPeers, &summary.MaxPeers, &summary.MinPeers,
			&summary.AvgSeeds, &summary.MaxSeeds, &summary.MinSeeds,
			&summary.AvgTorrents, &summary.MaxTorrents, &summary.MinTorrents,
			&summary.Samples, &rawGeoData,
		); err != nil {
			http.Error(w, "Failed to scan summary row", http.StatusInternalServerError)
			return
		}
		if rawGeoData.Valid {
			json.Unmarshal([]byte(rawGeoData.String), &summary.GeoLocation)
		}
		results = append(results, summary)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

func statsHandler(w http.ResponseWriter, r *http.Request) {
	query := "SELECT id, server_address, timestamp, stats_data, geo_location_data FROM stats WHERE 1=1"
	args := []interface{}{}
	if server := r.URL.Query().Get("server"); server != "" {
		query += " AND server_address = ?"
		args = append(args, server)
	}
	query += " ORDER BY timestamp DESC"
	if limit := r.URL.Query().Get("limit"); limit != "" {
		if limitVal, err := strconv.Atoi(limit); err == nil && limitVal > 0 {
			query += " LIMIT ?"
			args = append(args, limitVal)
		}
	} else {
		query += " LIMIT 100"
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		http.Error(w, "Database query failed", http.StatusInternalServerError)
		log.Printf("API DB query failed: %v", err)
		return
	}
	defer rows.Close()
	var results []StatRecord
	for rows.Next() {
		var record StatRecord
		var rawGeoData sql.NullString
		if err := rows.Scan(&record.ID, &record.ServerAddress, &record.Timestamp, &record.StatsData, &rawGeoData); err != nil {
			http.Error(w, "Failed to scan row", http.StatusInternalServerError)
			return
		}
		if rawGeoData.Valid {
			json.Unmarshal([]byte(rawGeoData.String), &record.GeoLocation)
		}
		results = append(results, record)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

func resolveAndExpandServers(initialServers []string) []string {
	uniqueIPsWithPorts := make(map[string]struct{})
	for _, server := range initialServers {
		host, port, _ := net.SplitHostPort(server)
		if host == "" {
			host = server
		}
		if port == "" {
			port = "6969"
		}
		if net.ParseIP(host) != nil {
			uniqueIPsWithPorts[net.JoinHostPort(host, port)] = struct{}{}
			continue
		}
		log.Printf("Resolving hostname: %s", host)
		ips, err := net.LookupIP(host)
		if err != nil {
			log.Printf("WARN: Could not resolve hostname '%s', skipping: %v", host, err)
			continue
		}
		log.Printf("Found %d IP(s) for %s: %v", len(ips), host, ips)
		for _, ip := range ips {
			uniqueIPsWithPorts[net.JoinHostPort(ip.String(), port)] = struct{}{}
		}
	}
	finalServerList := make([]string, 0, len(uniqueIPsWithPorts))
	for ipWithPort := range uniqueIPsWithPorts {
		finalServerList = append(finalServerList, ipWithPort)
	}
	return finalServerList
}

func getGeoIP(ip string) GeoIPInfo {
	cacheMutex.RLock()
	geo, found := geoCache[ip]
	cacheMutex.RUnlock()
	if found {
		log.Printf("GeoIP cache HIT for %s", ip)
		return geo
	}
	log.Printf("GeoIP cache MISS for %s. Fetching from API...", ip)
	url := fmt.Sprintf("http://ip-api.com/json/%s?fields=61439", ip)
	var newGeo GeoIPInfo
	resp, err := http.Get(url)
	if err != nil {
		log.Printf("ERROR: Could not fetch GeoIP for %s: %v", ip, err)
		newGeo.Status = "fail"
	} else {
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if err := json.Unmarshal(body, &newGeo); err != nil {
			log.Printf("ERROR: Could not parse GeoIP JSON for %s: %v", ip, err)
			newGeo.Status = "fail"
		}
	}
	cacheMutex.Lock()
	geoCache[ip] = newGeo
	cacheMutex.Unlock()
	return newGeo
}

func initDB(filepath string) (*sql.DB, error) {
	log.Printf("Using database file: %s", filepath)
	database, err := sql.Open("sqlite3", filepath)
	if err != nil {
		return nil, err
	}
	statement, err := database.Prepare(`
        CREATE TABLE IF NOT EXISTS stats (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            server_address TEXT NOT NULL,
            timestamp DATETIME NOT NULL,
            stats_data TEXT,
            geo_location_data TEXT
        )
    `)
	if err != nil {
		return nil, err
	}
	_, err = statement.Exec()
	return database, err
}

func insertStat(record StatRecord) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	geoData, err := json.Marshal(record.GeoLocation)
	if err != nil {
		return fmt.Errorf("could not marshal geo data: %w", err)
	}
	stmt, err := tx.Prepare("INSERT INTO stats (server_address, timestamp, stats_data, geo_location_data) VALUES (?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	_, err = stmt.Exec(record.ServerAddress, record.Timestamp, record.StatsData, geoData)
	if err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func scrapeAndStore(serverIPWithPort string, ts time.Time) {
	log.Printf("Scraping server: %s", serverIPWithPort)
	hostIP, port, _ := net.SplitHostPort(serverIPWithPort)
	geoInfo := getGeoIP(hostIP)
	scrapeHost := hostIP
	if ip := net.ParseIP(hostIP); ip != nil && ip.To4() == nil {
		scrapeHost = fmt.Sprintf("[%s]", scrapeHost)
	}
	url := fmt.Sprintf("http://%s:%s/stats?mode=everything", scrapeHost, port)
	resp, err := http.Get(url)
	if err != nil {
		log.Printf("ERROR: Could not fetch stats from %s: %v", serverIPWithPort, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("ERROR: Bad response from %s: %s", serverIPWithPort, resp.Status)
		return
	}
	xmlBody, _ := io.ReadAll(resp.Body)
	var stats OpentrackerStats
	if err := xml.Unmarshal(xmlBody, &stats); err != nil {
		log.Printf("ERROR: Failed to parse XML from %s: %v", serverIPWithPort, err)
		return
	}
	jsonData, _ := json.Marshal(stats)
	record := StatRecord{
		ServerAddress: hostIP,
		Timestamp:     ts,
		StatsData:     jsonData,
		GeoLocation:   geoInfo,
	}
	if err := insertStat(record); err != nil {
		log.Printf("ERROR: Could not save record for %s to DB: %v", hostIP, err)
	} else {
		log.Printf("Successfully saved full record for %s", hostIP)
	}
}

func loadServerConfig() []string {
	servers := make(map[int]string)
	for _, e := range os.Environ() {
		pair := strings.SplitN(e, "=", 2)
		if strings.HasPrefix(pair[0], "BT_TRACK_SERVER_") {
			key := strings.TrimPrefix(pair[0], "BT_TRACK_SERVER_")
			if index, err := strconv.Atoi(key); err == nil {
				servers[index] = pair[1]
			}
		}
	}
	var keys []int
	for k := range servers {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	var sortedServers []string
	for _, k := range keys {
		sortedServers = append(sortedServers, servers[k])
	}
	return sortedServers
}

func loadScrapeInterval() time.Duration {
	intervalStr := os.Getenv("SCRAPE_INTERVAL_SECONDS")
	if interval, err := strconv.Atoi(intervalStr); err == nil && interval > 0 {
		return time.Duration(interval) * time.Second
	}
	return 60 * time.Second
}

func runScraper(servers []string, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	log.Println("Performing initial scrape...")
	scrapeAllServers(servers)
	for range ticker.C {
		log.Println("Ticker fired: scraping all servers...")
		scrapeAllServers(servers)
	}
}

func scrapeAllServers(servers []string) {
	var wg sync.WaitGroup
	timestamp := time.Now().UTC()
	for _, serverAddr := range servers {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			scrapeAndStore(addr, timestamp)
		}(serverAddr)
	}
	wg.Wait()
	log.Println("Finished scraping for this interval.")
}
