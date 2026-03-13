# Proxy Checker Tool

A command-line tool for downloading, checking, and saving working proxies (HTTP & SOCKS5).

## Features

- **Auto-download** proxies from 10+ public sources
- **Concurrent checking** with up to 100 threads for fast scanning
- **Protocol detection** — tests both `http` and `socks5`
- **Persistent storage** — saves working proxies to `proxies.json`
- **Statistics** — view fastest, slowest, and average response times
- **Rich CLI** — interactive terminal UI with progress bars

## Requirements

- Python 3.8+
- See `requirements.txt`

## Installation

```bash
git clone https://github.com/yourusername/proxy-checker.git
cd proxy-checker
pip install -r requirements.txt
```

## Usage

```bash
python main.py
```

### Available Commands

| Command | Description              |
|---------|--------------------------|
| `start` | Start scanning proxies   |
| `stats` | Show proxy statistics    |
| `clear` | Clear the screen         |
| `help`  | Show available commands  |
| `exit`  | Exit the program         |

## Output

Working proxies are saved to `proxies.json` in the following format:

```json
[
    {
        "ip": "1.2.3.4",
        "port": 8080,
        "protocol": "http",
        "response_time": 342,
        "checked": "2025-01-01 12:00:00"
    }
]
```

## Notes

- Proxy scanning runs in a continuous loop with a **10-minute interval** between scans
- Proxies are tested against `http://httpbin.org/ip`
- SSL warnings are suppressed for proxy compatibility

## License

MIT