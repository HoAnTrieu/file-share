"""Local Windows monitor. No network listener and no user-supplied remote commands."""
import json
from pathlib import Path
import queue
import threading
import time
import tkinter as tk
from urllib.request import urlopen

INSTANCE = "i-00b99e2e7d5f9b1c7"
BASE = "https://transfer-aws.mrhattheit.org/api/"
PROBE = r"""python3 -I -B - <<'PY'
import json, os, shutil, subprocess, time
def disk(path):
    d = shutil.disk_usage(path)
    return [d.total / 2**30, d.free / 2**30]
def read(path):
    with open(path) as f:
        return f.read()
def sockets(state):
    lines = subprocess.check_output(['ss','-Hnt','state',state,'( sport = :443 or sport = :80 )'])
    return len(lines.splitlines())
dev = next(r.split()[0] for r in read('/proc/net/route').splitlines()[1:] if r.split()[1]=='00000000')
mem = {r.split(':')[0]:int(r.split()[1]) for r in read('/proc/meminfo').splitlines()}
def counters():
    cpu = list(map(int, read('/proc/stat').splitlines()[0].split()[1:9]))
    net = [int(read('/sys/class/net/'+dev+'/statistics/'+k+'_bytes')) for k in ('rx','tx')]
    return [sum(cpu),sum(cpu[3:5])]+net+[time.monotonic()]
initial = counters()
time.sleep(1)
path = '/srv/transfer-data'
print(json.dumps(dict(root=disk('/'),data=disk(path) if os.path.ismount(path) else None,
    ram=100*(1-mem['MemAvailable']/mem['MemTotal']),connections=sockets('established'),
    syn=sockets('syn-recv'),initial=initial,counters=counters())))
PY"""


def rates(old, new):
    if not old:
        return None
    total, idle, rx, tx, seconds = [b-a for a, b in zip(old, new)]
    if min(total, seconds) <= 0 or min(rx, tx, idle) < 0 or idle > total or seconds > 150:
        return None
    return 100*(total-idle)/total, rx*8e-6/seconds, tx*8e-6/seconds


def warnings(host, rate, waiting):
    notes = []
    if host is None:
        notes.append("Thiếu dữ liệu máy chủ")
    else:
        for key, label in (("data", "Dữ liệu"), ("root", "Hệ thống")):
            disk = host[key]
            if not disk:
                notes.append(label + ": chưa gắn ổ")
            elif disk[1] < disk[0] * .2:
                notes.append(f"{label} còn {disk[1]:.1f} GiB")
        if host["ram"] >= 90:
            notes.append("RAM ≥ 90%")
        if host["syn"] >= 20:
            notes.append("Nhiều kết nối bắt tay dở")
        if host["connections"] >= 100:
            notes.append("≥ 100 kết nối web")
    if rate and rate[0] >= 90:
        notes.append("CPU ≥ 90%")
    if waiting is not None and waiting >= 5:
        notes.append(f"{waiting} lượt chờ")
    return notes


def read_host():
    import boto3
    from botocore.config import Config
    session = boto3.Session(profile_name="personal", region_name="ap-southeast-1")
    client = session.client("ssm", config=Config(connect_timeout=5, read_timeout=8,
                                               retries={"total_max_attempts": 2}))
    cmd = client.send_command(InstanceIds=[INSTANCE], DocumentName="AWS-RunShellScript",
                              Comment="TRANSFER local monitor: aggregate host metrics",
                              TimeoutSeconds=30, Parameters={"commands": [PROBE], "executionTimeout": ["20"]})
    for _ in range(9):
        time.sleep(2)
        try:
            info = client.get_command_invocation(CommandId=cmd["Command"]["CommandId"], InstanceId=INSTANCE)
        except client.exceptions.InvocationDoesNotExist:
            continue
        if info["Status"] == "Success":
            return json.loads(info["StandardOutputContent"])
        if info["Status"] not in ("Pending", "InProgress", "Delayed"):
            raise RuntimeError("SSM")
    raise TimeoutError


def public(path):
    with urlopen(BASE + path, timeout=5) as response:
        return json.loads(response.read(8192))


def read_web():
    health = public("healthz")
    if health.get("status") != "ok":
        raise RuntimeError("HTTPS")
    return health["version"]


def read_queue():
    data = public("queue/status")
    return [(int(data[lane]["active"]), int(data[lane]["waiting"])) for lane in ("upload", "download")]


def worker(events, key, fetch, period):
    while True:
        start = time.monotonic()
        try:
            value = fetch()
            error = ""
        except Exception as exc:
            value = None
            error = type(exc).__name__
        events.put((key, value, error, time.monotonic(), time.strftime("%H:%M:%S")))
        time.sleep(max(5, period - (time.monotonic()-start)))


INK, TEAL, BLUE, AMBER = "#142337", "#007665", "#2058ae", "#944600"
PAPER, FAINT, RULE = "#ffffff", "#50647a", "#dfE7ef"


class Monitor:
    def __init__(self, root, live=True):
        self.root = root
        root.title("TRANSFER.EXE  •  AWS Singapore")
        icon = Path(__file__).resolve().with_name("cloud-pulse.ico")
        if icon.is_file() and root.tk.call("tk", "windowingsystem") == "win32":
            root.iconbitmap(str(icon))
        root.configure(bg=PAPER)
        root.resizable(False, False)
        self.events = queue.Queue()
        self.samples = {}
        self.history = []
        self.previous = self.rate = None
        self.pin = tk.BooleanVar()
        bar = tk.Frame(root, bg=INK, padx=16, pady=9)
        bar.pack(fill="x")
        tk.Label(bar, text="TRANSFER.EXE", font=("Consolas", 14, "bold"),
                 fg=PAPER, bg=INK).pack(side="left")
        tk.Checkbutton(bar, text="Ghim", variable=self.pin, bg=INK, fg=PAPER,
                       activebackground=INK, activeforeground=PAPER, selectcolor=TEAL,
                       command=lambda: root.attributes("-topmost", self.pin.get())).pack(side="right")
        self.panel = tk.Canvas(root, width=412, height=496, bg=PAPER, highlightthickness=0)
        self.panel.pack()
        self.sources = {"host": (read_host, 60), "web": (read_web, 15), "queue": (read_queue, 15)}
        if live:
            for key, (fetch, period) in self.sources.items():
                threading.Thread(target=worker, args=(self.events, key, fetch, period), daemon=True).start()
        self.tick()

    def tick(self):
        while not self.events.empty():
            key, value, error, when, stamp = self.events.get_nowait()
            self.samples[key] = value, error, when, stamp
            if key == "host":
                self.rate = None
                if value:
                    now = value["counters"]
                    self.rate = rates(self.previous or value["initial"], now)
                    self.previous = now
                else:
                    self.previous = None
                self.history = (self.history + [self.rate])[-30:]
        self.draw()
        self.root.after(1000, self.tick)

    def fresh(self, key):
        if key in self.samples:
            value, _, when, _ = self.samples[key]
            if time.monotonic()-when < self.sources[key][1] + 25:
                return value
        return None

    def draw(self):
        c = self.panel
        c.delete("all")

        def text(x, y, label, color=INK, size=10, bold=False, right=False):
            c.create_text(x, y, text=label, fill=color, anchor="e" if right else "w",
                          font=("Segoe UI", size, "bold" if bold else "normal"))

        web, host, lanes = (self.fresh(k) for k in ("web", "host", "queue"))
        rate = self.rate if host else None
        text(17, 19, "Singapore   /   t3.small", INK, 11, True)
        status = "HTTPS hoạt động" if web else ("Mất HTTPS" if "web" in self.samples else "Đang kết nối")
        text(395, 19, status, TEAL if web else AMBER, 10, True, True)
        text(17, 43, "transfer-aws.mrhattheit.org", FAINT, 9)
        text(395, 43, web or "—", FAINT, 9, right=True)

        def meter(y, label, percent, reading):
            color = AMBER if percent is not None and percent >= 80 else TEAL
            text(17, y, label, bold=True)
            text(395, y, reading, right=True)
            c.create_rectangle(18, y+14, 394, y+19, fill=RULE, outline="")
            if percent:
                c.create_rectangle(18, y+14, 18+3.76*percent, y+19, fill=color, outline="")

        def pct(v):
            return f"{v:.1f} %" if v is not None else "—"

        meter(76, "CPU", rate[0] if rate else None, pct(rate[0] if rate else None))
        ram = host["ram"] if host else None
        meter(117, "RAM", ram, pct(ram))
        for y, key, label in ((158, "data", "Ổ dữ liệu"), (199, "root", "Ổ hệ thống")):
            disk = host and host[key]
            used = 100*(1-disk[1]/disk[0]) if disk else None
            meter(y, label, used, f"{used:.0f}%  •  Còn {disk[1]:.2f} / {disk[0]:.1f} GiB" if disk else "—")

        text(17, 245, "↓ Nhận   " + (f"{rate[1]:.2f} Mbps" if rate else "—"), BLUE, 10, True)
        text(395, 245, "↑ Gửi   " + (f"{rate[2]:.2f} Mbps" if rate else "—"), TEAL, 10, True, True)
        peak = max([.01] + [max(v[1:]) for v in self.history if v])
        for y in (267, 292, 317):
            c.create_line(18, y, 394, y, fill=RULE)
        for index, color in ((1, BLUE), (2, TEAL)):
            last = None
            for n, sample in enumerate(reversed(self.history)):
                if sample is None:
                    last = None
                    continue
                x, y = 394-n*12.95, 317-50*sample[index]/peak
                if last:
                    c.create_line(*last, x, y, fill=color, width=2)
                c.create_oval(x-2, y-2, x+2, y+2, fill=color, outline="")
                last = x, y
        text(17, 331, "30 mẫu gần nhất", FAINT, 9)
        text(395, 331, f"Thang 0 – {peak:.2f} Mbps", FAINT, 9, right=True)
        text(17, 357, "Kết nối web: " + (str(host["connections"]) if host else "—"))
        text(395, 357, "Chờ bắt tay: " + (str(host["syn"]) if host else "—"), right=True)
        for x, name, lane in ((17, "Tải lên", 0), (395, "Tải xuống", 1)):
            label = "%d chạy, %d chờ" % lanes[lane] if lanes else "—"
            text(x, 380, f"{name}: {label}", size=9, right=bool(lane))
        notes = warnings(host, rate, sum(w for _, w in lanes) if lanes else None)
        if not host:
            notes = ["Đang lấy mẫu EC2…" if "host" not in self.samples else
                     "Mất mẫu EC2. Kiểm tra mạng và phiên AWS personal."] + notes[1:]
        if not lanes:
            notes.append("Thiếu số liệu hàng đợi")
        if not web:
            notes.insert(0, "Chưa xác nhận HTTPS")
        message = " · ".join(notes) or "Chưa thấy chỉ số vượt ngưỡng cảnh báo."
        c.create_rectangle(0, 400, 412, 460, outline="", fill="#fff3de" if notes else "#e5f5f1")
        item = c.create_text(17, 430, text=message, width=380, anchor="w", fill=AMBER if notes else TEAL,
                             font=("Segoe UI", 10, "bold"))
        if c.bbox(item)[3] > 459:
            c.itemconfigure(item, font=("Segoe UI", 8))
        for x, key, label in ((17, "host", "EC2"), (395, "web", "Web")):
            stamp = self.samples[key][3] if self.fresh(key) else "—"
            text(x, 477, f"{label}  {stamp}  /  {self.sources[key][1]}s", FAINT, 9, right=x == 395)


if __name__ == "__main__":
    window = tk.Tk()
    Monitor(window)
    window.mainloop()
