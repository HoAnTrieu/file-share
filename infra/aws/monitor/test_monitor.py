import unittest
import sys
import time
import tkinter as tk
from monitor import Monitor, rates, warnings


class MonitorTest(unittest.TestCase):
    @unittest.skipUnless(sys.platform == "win32", "Windows ICO")
    def test_window_icon(self):
        import ctypes
        root = tk.Tk()
        self.addCleanup(root.destroy)
        root.attributes("-alpha", 0)
        Monitor(root, live=False)
        root.update()
        hwnd = int(root.tk.call("wm", "frame", root._w), 16)
        # On Windows Tk's getter can be empty even with a native ICO set.
        self.assertTrue(ctypes.windll.user32.SendMessageW(hwnd, 0x007F, 1, 0))  # WM_GETICON

    def test_rates(self):
        a = [100, 50, 10, 20, 10]
        b = [200, 125, 1000010, 500020, 20]
        self.assertEqual(rates(a, b), (25, .8, .4))
        for old in (None, b, [150, 100, 2000000, 0, 15]):
            self.assertIsNone(rates(old, b))

    def test_warnings(self):
        self.assertTrue(warnings(None, None, None))
        host = dict(data=[38, 25], root=[12, 6], ram=40, connections=4, syn=0)
        self.assertFalse(warnings(host, (10, 500, 500), 0))
        host.update(data=[38, 2], syn=30)
        self.assertGreaterEqual(len(warnings(host, (98, 0, 0), 10)), 4)

    def test_window_does_not_show_stale_data(self):
        root = tk.Tk()
        self.addCleanup(root.destroy)
        root.withdraw()
        app = Monitor(root, live=False)
        now = time.monotonic()
        host = dict(initial=[10, 2, 0, 0, 10], counters=[110, 52, 0, 0, 11],
                    data=[38, 29], root=[12, 8], ram=42, connections=1, syn=0)
        for key, value in (("web", "test"), ("host", host), ("queue", [(1, 0), (0, 0)])):
            app.events.put((key, value, "", now, "10:05:00"))
        app.tick()
        self.assertEqual(app.rate[0], 50)
        app.samples["host"] = host, "", now-100, "10:03:20"
        self.assertIsNone(app.fresh("host"))
        app.events.put(("host", None, "LoginError", now, "10:06:00"))
        app.tick()
        self.assertIsNone(app.rate)
        self.assertEqual(app.fresh("web"), "test")
        c = app.panel
        labels = [c.itemcget(i, "text") for i in c.find_all() if c.type(i) == "text"]
        self.assertTrue(any("Mất mẫu" in s for s in labels))
        self.assertNotIn("50.0 %", labels)


if __name__ == "__main__":
    unittest.main()
