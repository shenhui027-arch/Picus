from datetime import datetime, timezone
from pathlib import Path
import runpy
import unittest

checkout = runpy.run_path(str(Path(__file__).with_name("lab-checkout.py")))["checkout"]


class CheckoutTest(unittest.TestCase):
    def test_shared_dependency_does_not_imply_joint_recovery(self):
        end = datetime.now(timezone.utc)
        case = checkout(end, shared_cache=True)
        self.assertEqual({e["client"] for e in case["dependencies"] if e["server"] == "lab-redis"},
                         {"lab-inventory", "lab-ledger"})
        alerts = [s["payload"]["alerts"][0] for s in case["steps"]]
        self.assertEqual(len(alerts), 14)
        self.assertEqual(len({a["fingerprint"] for a in alerts}), 5)
        self.assertTrue(all(a["labels"]["namespace"] == "checkout-shared" for a in alerts))
        recovered = {a["labels"]["service"]: a["endsAt"] for a in alerts if a["status"] == "resolved"}
        self.assertLess(recovered["lab-inventory"], recovered["lab-redis"])
        self.assertLess(recovered["lab-redis"], recovered["lab-ledger"])
        self.assertGreater(alerts[-3]["startsAt"], recovered["lab-redis"])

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
