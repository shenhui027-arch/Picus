from datetime import datetime, timezone
from pathlib import Path
import runpy
import unittest

checkout = runpy.run_path(str(Path(__file__).with_name("lab-checkout.py")))["checkout"]


class CheckoutTest(unittest.TestCase):
    def test_three_hosts_keep_separate_alert_identities(self):
        end = datetime.now(timezone.utc)
        baseline = checkout(end)
        expanded = checkout(end, with_hosts=True)
        self.assertEqual(len(baseline["steps"]), 10)
        alerts = [step["payload"]["alerts"][0] for step in expanded["steps"]]
        self.assertEqual(len(alerts), 12)
        self.assertEqual({a["labels"]["host_name"] for a in alerts}, {"hadoop101", "hadoop102", "hadoop103"})
        self.assertEqual({a["labels"]["service"] for a in alerts[:4]}, {"lab-redis", "lab-ledger", "lab-payment", "lab-checkout"})
        self.assertTrue({a["fingerprint"] for a in alerts}.isdisjoint(
            step["payload"]["alerts"][0]["fingerprint"] for step in baseline["steps"]))
        # A delayed resolution belongs to the first episode only.
        reopened, late, recovered = alerts[-3:]
        self.assertEqual(reopened["fingerprint"], late["fingerprint"])
        self.assertLess(late["endsAt"], reopened["startsAt"])
        self.assertEqual(reopened["startsAt"], recovered["startsAt"])


if __name__ == "__main__":
    unittest.main()
