import unittest
from pathlib import Path
from playwright.sync_api import sync_playwright

HERE = Path(__file__).resolve().parent


class Probe(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        pw = sync_playwright().start()
        cls.addClassCleanup(pw.stop)
        cls.browser = pw.chromium.launch(headless=False)
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.page = self.browser.new_page()
        self.addCleanup(self.page.close)
        src = (HERE.parent / 'web/app.js').read_text('utf8')
        self.page.add_script_tag(content=src[src.index('class CompressionError'):src.index('// XHR exposes')])
        self.page.add_script_tag(content='async function sendPart() {}')
        script = HERE / 'probe_compression.js'
        self.assertTrue(script.exists(), 'missing browser probe')
        self.page.add_script_tag(path=script)
        self.page.evaluate("installProbe('p5')")

    def test_boundary(self):
        m = self.page.evaluate("async () => {await encodePart(new ArrayBuffer(65536),'auto'); return metrics}")
        self.assertEqual((m['full'], m['probes']), (1, 0))

    def test_misleading_samples(self):
        result = self.page.evaluate("""async () => {
          const data = new Uint8Array(1024*1024);
          for (const start of [0, data.length/2-16384, data.length-16384])
            crypto.getRandomValues(data.subarray(start,start+(start===data.length/2-16384?32768:16384)));
          const first = await encodePart(data.buffer,'auto');
          const zeros = new Uint8Array(data.length);
          for(let i=16384;i<data.length-16384;i+=16384)
            if(i<data.length/2-16384 || i>=data.length/2+16384)
              crypto.getRandomValues(zeros.subarray(i,i+16384));
          const second = await encodePart(zeros.buffer,'auto');
          return [first.encoding, second.encoding, metrics.full, metrics.probes];
        }""")
        self.assertEqual(result, ['raw', 'gzip', 1, 2])

    def test_retry(self):
        self.assertEqual(self.page.evaluate("""async () => {
          for(let i=0;i<2;i++) await sendPart('/parts/1',{},new ArrayBuffer(100));
          return metrics.put_bytes;
        }"""), 200)


if __name__ == '__main__':
    unittest.main()
