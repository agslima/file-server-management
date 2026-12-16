"""Contract tests for the declarative PR label catalog."""
from __future__ import annotations

import json
import re
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CATALOG = ROOT / "docs/verification/pr-label-catalog.json"
MAPPING = ROOT / "docs/verification/change-mapping.json"
INVARIANTS = ROOT / "docs/verification/invariants.md"


class PRLabelCatalogTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.catalog = json.loads(CATALOG.read_text(encoding="utf-8"))
        cls.mapping = json.loads(MAPPING.read_text(encoding="utf-8"))
        cls.names = [item["name"] for item in cls.catalog["labels"]]

    def test_catalog_has_exactly_28_unique_reserved_labels(self):
        self.assertEqual(len(self.names), 28)
        self.assertEqual(len(set(self.names)), len(self.names))
        self.assertTrue(all(name.startswith(
            ("area: ", "size: ", "profile: ", "invariant: ", "triage: ")
        ) for name in self.names))

    def test_area_labels_match_mapping_catalog(self):
        expected = {f"area: {area}" for area in self.mapping["area_catalog"]}
        actual = {name for name in self.names if name.startswith("area: ")}
        self.assertEqual(actual, expected)

    def test_invariant_labels_match_normative_catalog(self):
        source = INVARIANTS.read_text(encoding="utf-8")
        expected_ids = set(re.findall(r"\| \*\*(INV-[A-Z]+)\*\* \|", source))
        actual_ids = {
            name.removeprefix("invariant: ")
            for name in self.names if name.startswith("invariant: ")
        }
        self.assertEqual(actual_ids, expected_ids)

    def test_size_and_profile_vocabularies_match_planner(self):
        self.assertEqual(
            {name for name in self.names if name.startswith("size: ")},
            {f"size: {value}" for value in ("XS", "S", "M", "L", "XL")},
        )
        self.assertEqual(
            {name for name in self.names if name.startswith("profile: ")},
            {f"profile: R{risk} / L{risk + 1}" for risk in range(4)},
        )
        self.assertEqual(
            {name for name in self.names if name.startswith("triage: ")},
            {"triage: unmapped-paths"},
        )

    def test_each_definition_has_valid_github_metadata(self):
        for item in self.catalog["labels"]:
            with self.subTest(label=item.get("name")):
                self.assertRegex(item["color"], r"^[0-9a-fA-F]{6}$")
                self.assertTrue(item["description"].strip())
                self.assertLessEqual(len(item["description"]), 100)


if __name__ == "__main__":
    unittest.main()
