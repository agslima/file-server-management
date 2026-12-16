"""Contract tests for the declarative PR label catalog."""

from __future__ import annotations

import json
import re
import unittest
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
CATALOG = ROOT / "docs/verification/pr-label-catalog.json"
MAPPING = ROOT / "docs/verification/change-mapping.json"
INVARIANTS = ROOT / "docs/verification/invariants.md"


class PRLabelCatalogTests(unittest.TestCase):
    catalog: dict[str, Any]
    mapping: dict[str, Any]
    names: list[str]

    @classmethod
    def setUpClass(cls) -> None:
        cls.catalog = json.loads(CATALOG.read_text(encoding="utf-8"))
        cls.mapping = json.loads(MAPPING.read_text(encoding="utf-8"))
        cls.names = [item["name"] for item in cls.catalog["labels"]]

    def test_catalog_has_exactly_28_unique_reserved_labels(self) -> None:
        assert len(self.names) == 28
        assert len(set(self.names)) == len(self.names)
        assert all(
            name.startswith(
                ("area: ", "size: ", "profile: ", "invariant: ", "triage: ")
            )
            for name in self.names
        )

    def test_area_labels_match_mapping_catalog(self) -> None:
        expected = {f"area: {area}" for area in self.mapping["area_catalog"]}
        actual = {name for name in self.names if name.startswith("area: ")}
        assert actual == expected

    def test_invariant_labels_match_normative_catalog(self) -> None:
        source = INVARIANTS.read_text(encoding="utf-8")
        expected_ids = set(re.findall(r"\| \*\*(INV-[A-Z]+)\*\* \|", source))
        actual_ids = {
            name.removeprefix("invariant: ")
            for name in self.names
            if name.startswith("invariant: ")
        }
        assert actual_ids == expected_ids

    def test_size_and_profile_vocabularies_match_planner(self) -> None:
        assert {name for name in self.names if name.startswith("size: ")} == {
            f"size: {value}" for value in ("XS", "S", "M", "L", "XL")
        }
        assert {name for name in self.names if name.startswith("profile: ")} == {
            f"profile: R{risk} / L{risk + 1}" for risk in range(4)
        }
        assert {name for name in self.names if name.startswith("triage: ")} == {
            "triage: unmapped-paths"
        }

    def test_each_definition_has_valid_github_metadata(self) -> None:
        for item in self.catalog["labels"]:
            with self.subTest(label=item.get("name")):
                assert re.search(r"^[0-9a-fA-F]{6}$", item["color"])
                assert item["description"].strip()
                assert len(item["description"]) <= 100


if __name__ == "__main__":
    unittest.main()
