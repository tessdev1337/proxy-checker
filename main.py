import requests
import concurrent.futures
import time
import os
import json
import re
import certifi
import urllib3

from colorama import init
from datetime import datetime
from rich.console import Console
from rich.prompt import Prompt, Confirm
from rich.progress import Progress, SpinnerColumn, BarColumn, TimeRemainingColumn
from rich.table import Table
from requests.adapters import HTTPAdapter
from requests.packages.urllib3.util.retry import Retry

init(autoreset=True)
urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)

PROXY_URLS = [
    "https://api.proxyscrape.com/v2/?request=displayproxies&protocol=http",
    "https://api.proxyscrape.com/v2/?request=displayproxies&protocol=socks5",
    "https://raw.githubusercontent.com/TheSpeedX/PROXY-List/master/http.txt",
    "https://raw.githubusercontent.com/TheSpeedX/PROXY-List/master/socks5.txt",
    "https://raw.githubusercontent.com/ShiftyTR/Proxy-List/master/proxy.txt",
    "https://raw.githubusercontent.com/mmpx12/proxy-list/master/socks5.txt",
    "https://raw.githubusercontent.com/monosans/proxy-list/main/proxies/http.txt",
    "https://raw.githubusercontent.com/monosans/proxy-list/main/proxies/socks5.txt",
    "https://raw.githubusercontent.com/roosterkid/openproxylist/main/HTTPS_RAW.txt",
    "https://raw.githubusercontent.com/roosterkid/openproxylist/main/SOCKS5_RAW.txt",
]

PROXY_FILE = "proxies.json"

BANNER = """
Proxy Checker
=============
"""

def set_title(title):
    if os.name == "nt":
        import ctypes
        ctypes.windll.kernel32.SetConsoleTitleW(title)
    else:
        print(f'\033]0;{title}\a', end='', flush=True)


class ProxyTool:

    def __init__(self):
        self.console = Console()
        self.proxies_ok = []
        self.load_saved()

    def clear(self):
        os.system("cls" if os.name == "nt" else "clear")

    def banner(self):
        self.clear()
        self.console.print(BANNER, style="bold")
        self.console.print("Type 'help' for commands\n")

    def create_session(self):
        session = requests.Session()

        retry = Retry(
            total=3,
            backoff_factor=0.2,
            status_forcelist=[500, 502, 503, 504]
        )

        adapter = HTTPAdapter(max_retries=retry)

        session.mount("http://", adapter)
        session.mount("https://", adapter)

        session.verify = certifi.where()

        return session

    def download_proxies(self):
        found = set()

        session = self.create_session()
        headers = {"User-Agent": "Mozilla/5.0"}

        for url in PROXY_URLS:
            try:
                r = session.get(url, headers=headers, timeout=10)
                r.raise_for_status()

                for line in r.text.splitlines():
                    line = line.strip()

                    if re.match(r"^\d+\.\d+\.\d+\.\d+:\d+$", line):
                        found.add(line)

            except Exception:
                pass

        return list(found)

    def check_proxy(self, proxy):

        for proto in ["http", "socks5"]:
            try:
                start = time.time()

                px = {
                    "http": f"{proto}://{proxy}",
                    "https": f"{proto}://{proxy}"
                }

                r = requests.get(
                    "http://httpbin.org/ip",
                    proxies=px,
                    timeout=10,
                    verify=certifi.where()
                )

                delay = int((time.time() - start) * 1000)

                if r.status_code == 200:

                    ip, port = proxy.split(":")

                    return {
                        "ip": ip,
                        "port": int(port),
                        "protocol": proto,
                        "response_time": delay,
                        "checked": datetime.now().strftime("%Y-%m-%d %H:%M:%S")
                    }

            except Exception:
                continue

        return None

    def save_proxy(self, info):

        if not info:
            return

        if info in self.proxies_ok:
            return

        self.proxies_ok.append(info)

        with open(PROXY_FILE, "w") as f:
            json.dump(self.proxies_ok, f, indent=4)

    def load_saved(self):

        if os.path.exists(PROXY_FILE):

            try:
                with open(PROXY_FILE, "r") as f:
                    self.proxies_ok = json.load(f)

            except json.JSONDecodeError:
                self.proxies_ok = []

    def show_stats(self):

        table = Table(title="Stats")

        table.add_column("Item")
        table.add_column("Value")

        table.add_row("Saved proxies", str(len(self.proxies_ok)))

        if self.proxies_ok:

            fastest = min(self.proxies_ok, key=lambda x: x["response_time"])
            slowest = max(self.proxies_ok, key=lambda x: x["response_time"])

            avg = sum(p["response_time"] for p in self.proxies_ok) / len(self.proxies_ok)

            table.add_row("Fastest", f"{fastest['ip']} ({fastest['response_time']} ms)")
            table.add_row("Slowest", f"{slowest['ip']} ({slowest['response_time']} ms)")
            table.add_row("Average", f"{avg:.2f} ms")

        self.console.print(table)

    def start_scan(self):

        while True:

            self.banner()

            proxy_list = self.download_proxies()

            if not proxy_list:
                time.sleep(60)
                continue

            with Progress(
                SpinnerColumn(),
                "[progress.description]{task.description}",
                BarColumn(),
                TimeRemainingColumn(),
                transient=True
            ) as progress:

                task = progress.add_task("Checking proxies", total=len(proxy_list))

                with concurrent.futures.ThreadPoolExecutor(max_workers=100) as pool:

                    futures = {pool.submit(self.check_proxy, p): p for p in proxy_list}

                    for future in concurrent.futures.as_completed(futures):

                        result = future.result()

                        if result:
                            self.save_proxy(result)

                        progress.update(task, advance=1)

            time.sleep(600)

    def help(self):

        table = Table(show_header=False)

        table.add_column("Command")
        table.add_column("Description")

        table.add_row("start", "Start scanning proxies")
        table.add_row("stats", "Show proxy statistics")
        table.add_row("clear", "Clear screen")
        table.add_row("help", "Show commands")
        table.add_row("exit", "Exit program")

        self.console.print(table)

    def run(self):

        set_title("Proxy Tool")

        self.banner()

        while True:

            cmd = Prompt.ask("$").strip().lower()

            if cmd == "start":
                self.start_scan()

            elif cmd == "stats":
                self.show_stats()

            elif cmd == "help":
                self.help()

            elif cmd == "clear":
                self.banner()

            elif cmd == "exit":

                if Confirm.ask("Exit?"):
                    break

            else:
                self.console.print("Unknown command")


if __name__ == "__main__":

    app = ProxyTool()

    app.run()