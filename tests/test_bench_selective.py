import unittest
import bench_selective as bench


class Benchmark(unittest.TestCase):
    def test_cases(self):
        self.assertEqual(bench.cases(), bench.cases())

    def test_corruption(self):
        with self.assertRaises(ValueError):
            bench.validate(b'a', b'b')

    def test_timeout(self):
        self.assertIn('Lỗi: 1', bench.summarize([dict(error='timeout')]))


if __name__ == '__main__':
    unittest.main()
