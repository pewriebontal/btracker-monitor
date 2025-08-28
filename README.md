# Opentracker Stats Monitor

## Overview

This application is a monitoring and data collection tool designed to periodically scrape statistics from one or more Opentracker BitTorrent servers, especially for my own use case of tracking the statistics of my own trackers.

It resolves hostnames (including those with multiple IPs), enriches the data with geolocation information, stores the historical data in a permanent SQLite database, and exposes a flexible JSON API for querying both raw and aggregated time-series data.

The service is designed to run as a persistent, resilient daemon on a Linux server using `systemd`.

### Features

*   **Multi-Tracker Monitoring**: Scrape data from any number of trackers defined in the configuration.
*   **DNS Round-Robin Support**: Correctly resolves hostnames that point to multiple IP addresses and monitors each IP as an individual entity.
*   **GeoIP Enrichment**: Automatically fetches and caches geolocation data for each tracker IP.
*   **Persistent Storage**: All collected data is stored in a local SQLite database.
*   **Background Operation**: Runs as a background service, continuously scraping data at a configurable interval.
*   **Powerful JSON API**:
    *   Access raw, historical scrape data.
    *   Access aggregated summary data grouped by day, week, month, or year.
*   **Easy Configuration**: All settings are managed through a simple `.env` file.

---

## Deployment on a Linux Server with `systemd`

Running the application as a permanent service ensures it starts automatically on boot and restarts if it ever crashes. This guide uses `systemd`, the standard for modern Linux distributions.

### Step 1: Compile a Production Binary

First, compile the Go program into a single, self-contained executable. Do not use `go run` for production.

1.  On your development machine, navigate to the project directory and run the build command.

    ```sh
    # This creates a binary named 'tracker-monitor' in the current directory
    go build -o tracker-monitor tracker_monitor.go
    ```

2.  **(Optional) Cross-Compile for Linux:** If you are developing on Windows or macOS, you can create a Linux-compatible binary with this command:

    ```sh
    # This creates a Linux binary, regardless of your current OS
    GOOS=linux GOARCH=amd64 go build -o tracker-monitor tracker_monitor.go
    ```

### Step 2: Prepare the Server

Set up a secure location and a dedicated user for the application on your Linux server.

1.  **SSH into your Linux server.**

2.  **Create a dedicated system user** for the application. This user cannot be logged into and is more secure than running as root.

    ```sh
    sudo useradd --system --no-create-home --shell /bin/false tracker-monitor
    ```

3.  **Create directories** for the application binary, configuration, and data.

    ```sh
    # Main application directory
    sudo mkdir -p /opt/tracker-monitor
    # Directory for the SQLite database file
    sudo mkdir -p /opt/tracker-monitor/data
    ```

4.  **Copy your files to the server.** Use `scp` (or `rsync`) from your local machine to upload the compiled `tracker-monitor` binary and your `.env` configuration file.

    ```sh
    # Run these commands on your local machine
    scp ./tracker-monitor your_user@your_server_ip:/tmp/
    scp ./.env your_user@your_server_ip:/tmp/
    ```

5.  **Move files into place and set permissions** on the server.

    ```sh
    # Move the binary and config file
    sudo mv /tmp/tracker-monitor /opt/tracker-monitor/
    sudo mv /tmp/.env /opt/tracker-monitor/

    # Make the binary executable
    sudo chmod +x /opt/tracker-monitor/tracker-monitor

    # Set ownership for the entire directory to the application user
    sudo chown -R tracker-monitor:tracker-monitor /opt/tracker-monitor
    ```

6.  **Update your `.env` file.** Make sure the `DATABASE_PATH` points to the new data directory:

    ```sh
    # Edit this file on the server
    sudo vim /opt/tracker-monitor/.env
    ```

### Step 3: Create the `systemd` Service File

This file tells `systemd` how to manage the application.

1.  Create a new service unit file with `vim`.

    ```sh
    sudo vim /etc/systemd/system/tracker-monitor.service
    ```

2.  Copy and paste the following configuration into the file.

    ```ini
    [Unit]
    Description=Tracker Stats Monitor Service
    After=network.target

    [Service]
    User=tracker-monitor
    Group=tracker-monitor

    WorkingDirectory=/opt/tracker-monitor
    ExecStart=/opt/tracker-monitor/tracker-monitor

    Restart=always
    RestartSec=3

    StandardOutput=journal
    StandardError=journal

    # Security Hardening
    ProtectSystem=full
    PrivateTmp=true

    [Install]
    WantedBy=multi-user.target
    ```

3.  Save and exit the editor (press `Esc`, type `:wq`, and press `Enter`).

### Step 4: Enable and Start the Service

Activate the service with `systemd`.

1.  **Reload the `systemd` daemon** to make it aware of the new service file.

    ```sh
    sudo systemctl daemon-reload
    ```

2.  **Enable the service** to start automatically on boot.

    ```sh
    sudo systemctl enable tracker-monitor.service
    ```

3.  **Start the service** immediately.

    ```sh
    sudo systemctl start tracker-monitor.service
    ```

The application is now running as a permanent service.

---

## Configuration

Configuration is managed via a `.env` file located in the application's working directory (`/opt/tracker-monitor/`).

#### Example `.env` file:
```ini
# --- Opentracker Monitor Configuration ---

# List of servers to track. Use BT_TRACK_SERVER_1, _2, _3 etc.
# These can be hostnames, IPv4, or IPv6 addresses.
BT_TRACK_SERVER_1="42.42.42.42"
BT_TRACK_SERVER_2="69.69.69.69"
BT_TRACK_SERVER_3="2001:0db8:85a3::8a2e:0370:7334"

# (Optional) Interval in seconds between scrapes.
# Defaults to 60 if not set. Recommended: 120 to 300.
SCRAPE_INTERVAL_SECONDS="120"

# (Optional) The full file path for the SQLite database.
# Must be in a directory writable by the 'tracker-monitor' user.
DATABASE_PATH="/opt/tracker-monitor/data/tracker_stats.db"

# (Optional) The port for the public API server.
# Defaults to 8080 if not set.
API_PORT="9000"
```

---

## API Documentation

The service exposes a JSON API for retrieving collected data.

### Raw Scrape Data

#### `GET /api/v1/stats`
Retrieves the most recent raw data points collected by the scraper. Results are ordered from newest to oldest.

**Query Parameters:**

| Parameter | Description                                                 | Example                     |
| :-------- | :---------------------------------------------------------- | :-------------------------- |
| `server`  | **(Optional)** Filters results for a specific IP address.   | `?server=20.2.139.194`      |
| `limit`   | **(Optional)** The maximum number of records to return. Defaults to 100. | `?limit=10`                 |

**Example Response (`GET /api/v1/stats?limit=1`):**
```json
[
    {
        "id": 123,
        "server_address": "20.2.139.194",
        "timestamp": "2025-08-28T10:00:00.123Z",
        "stats_data": {
            "tracker_id": "531694845",
            "uptime": 180000,
            "torrents": { "count_iterator": 75000 },
            "peers": { "count": 11300 },
            "seeds": { "count": 4800 },
            "...": "..."
        },
        "geo_location": {
            "status": "success",
            "country": "Hong Kong",
            "countryCode": "HK",
            "city": "Hong Kong",
            "...": "..."
        }
    }
]
```

### Historical Summary Data

These endpoints provide aggregated statistics (averages, maximums, minimums) for each server, grouped by a specific time period.

#### `GET /api/v1/summary/daily`
Returns a day-by-day historical summary for all servers.

#### `GET /api/v1/summary/weekly`
Returns a week-by-week historical summary. The `period` format is `YYYY-WW`.

#### `GET /api/v1/summary/monthly`
Returns a month-by-month historical summary. The `period` format is `YYYY-MM`.

#### `GET /api/v1/summary/yearly`
Returns a year-by-year historical summary. The `period` format is `YYYY`.

**Query Parameters (for all summary endpoints):**

| Parameter | Description                                               | Example                   |
| :-------- | :-------------------------------------------------------- | :------------------------ |
| `server`  | **(Optional)** Filters summary results for a specific IP. | `?server=20.2.139.194`    |

**Example Response (`GET /api/v1/summary/daily`):**
```json
[
    {
        "period": "2025-08-28",
        "server_address": "20.2.139.194",
        "avg_peers": 10520.5,
        "max_peers": 11300,
        "min_peers": 9800,
        "avg_seeds": 4500.7,
        "max_seeds": 4800,
        "min_seeds": 4200,
        "avg_torrents": 75000,
        "max_torrents": 75100,
        "min_torrents": 74900,
        "samples": 720,
        "geo_location": { "country": "Hong Kong", "..." }
    },
    {
        "period": "2025-08-27",
        "server_address": "20.2.139.194",
        "avg_peers": 10300,
        "...": "..."
    }
]
```

---

## Managing the Service

Once installed, you can manage the service using standard `systemctl` commands.

*   **Check the status of the service:**
    (Tells you if it's running and shows recent logs)
    ```sh
    sudo systemctl status tracker-monitor.service
    ```

*   **View the logs in real-time:**
    ```sh
    sudo journalctl -u tracker-monitor.service -f
    ```

*   **Stop the service:**
    ```sh
    sudo systemctl stop tracker-monitor.service
    ```

*   **Restart the service:**
    (Required after updating the binary or the `.env` file)
    ```sh
    sudo systemctl restart tracker-monitor.service
    ```