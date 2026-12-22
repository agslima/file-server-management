# Only emit numeric metrics from the report into the job summary.
[.files[].mutations[].status] as $statuses |
def count_status($name): [$statuses[] | select(. == $name)] | length;
select(.baseline_verified == true and ($statuses | length) > 0) |
[($statuses | length), count_status("KILLED"), count_status("LIVED"), count_status("NOT COVERED"),
 count_status("NOT VIABLE"), count_status("TIMED OUT"), count_status("ERRORED"),
 count_status("SKIPPED"), .test_efficacy, .mutations_coverage, .elapsed_time] as $metrics |
select(all($metrics[]; type == "number")) |
"| Generated | Killed | Lived | Uncovered | Non-viable | Timed out | Errored | Skipped | Efficacy % | Coverage % | Seconds |",
"|---|---|---|---|---|---|---|---|---|---|---|",
"| " + ($metrics | map((. * 100 | round) / 100 | tostring) | join(" | ")) + " |",
(if ($metrics[1:5] | add) != $metrics[0] then
   "\n**Inconclusive.** Inspect incomplete or unclassified mutations."
 else "\nReview survivors and uncovered mutations in the artifact." end)
