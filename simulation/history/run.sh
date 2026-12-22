#!/bin/bash

# Cadence History Simulation Test Script
#
# Usage:
#   ./simulation/history/run.sh [OPTIONS]
#
# Examples:
#   # Run default scenario
#   ./simulation/history/run.sh --scenario default
#
#   # Run specific scenario
#   ./simulation/history/run.sh --scenario queuev2
#
#   # Run with custom timestamp
#   ./simulation/history/run.sh --scenario default --timestamp 2024-01-15-10-30-00
#
#   # Run with custom dockerfile
#   ./simulation/history/run.sh --scenario queuev2 --dockerfile-suffix .local
#
# TODO: Add simulation/history/README.md.  

set -eo pipefail

show_help() {
    cat << EOF
Cadence History Simulation Test Script

USAGE:
    $0 [OPTIONS]

OPTIONS:
    -s, --scenario SCENARIO      Test scenario to run (required)
                                Corresponds to testdata/history_simulation_SCENARIO.yaml

    -t, --timestamp TIMESTAMP   Custom timestamp for test naming (default: current time)
                                Format: YYYY-MM-DD-HH-MM-SS

    -d, --dockerfile-suffix SUFFIX  Dockerfile suffix for custom builds (default: empty)
                                   Example: .local for Dockerfile.local

    -h, --help                  Show this help message

EXAMPLES:
    # Run default scenario
    $0 --scenario default

    # Run specific scenario
    $0 --scenario queuev2

    # Run with custom timestamp
    $0 --scenario default --timestamp 2024-01-15-10-30-00

    # Run with custom dockerfile
    $0 --scenario queuev2 --dockerfile-suffix .local

EOF
}

# Default values
testCase=""
timestamp=""
dockerFileSuffix=""

# Parse command line arguments
while [[ $# -gt 0 ]]; do
    case $1 in
        -s|--scenario)
            testCase="$2"
            shift 2
            ;;
        -t|--timestamp)
            timestamp="$2"
            shift 2
            ;;
        -d|--dockerfile-suffix)
            dockerFileSuffix="$2"
            shift 2
            ;;
        -h|--help)
            show_help
            exit 0
            ;;
        --)
            shift
            break
            ;;
        -*)
            echo "Unknown option: $1" >&2
            echo "Use --help for usage information." >&2
            exit 1
            ;;
        *)
            echo "Unexpected positional argument: $1" >&2
            echo "Use --scenario to specify the test scenario." >&2
            echo "Use --help for usage information." >&2
            exit 1
            ;;
    esac
done

# Require scenario parameter
if [[ -z "$testCase" ]]; then
    echo "Error: --scenario parameter is required" >&2
    echo "" >&2
    show_help
    exit 1
fi

# Set default timestamp if not provided
if [[ -z "$timestamp" ]]; then
    timestamp="$(date '+%Y-%m-%d-%H-%M-%S')"
fi

testCfg="testdata/history_simulation_$testCase.yaml"
testName="test-$testCase-$timestamp"
resultFolder="history-simulator-output"
mkdir -p "$resultFolder"
eventLogsFile="$resultFolder/$testName-events.json"
testSummaryFile="$resultFolder/$testName-summary.txt"

echo "Building test image"
DOCKERFILE_SUFFIX=$dockerFileSuffix docker compose -f docker/github_actions/docker-compose-local-history-simulation.yml \
  build history-simulator

# print_lost_task_timeline prints who created a lost task, and the ownership events of its shard
# from a minute before the task was created until a minute after it was due.
function print_lost_task_timeline()
{
  jq -rn --argjson shard "$1" --arg category "$2" --argjson taskID "$3" '
    def secs: .[0:19] + "Z" | fromdateiso8601;
    def key: if .scheduledTime | startswith("0001") then "task \(.taskID)" else .scheduledTime[11:23] end;
    [inputs | select(
      (.EventName | IN("History Host Stopping", "History Host Started"))
      or (.ShardID == $shard and (
        (.EventName == "Create History Task" and .Payload.task_category == $category and .Payload.task_key.taskID == $taskID)
        or (.EventName | IN("Shard Acquired", "Shard Closed"))
        or (.EventName == "Range Complete History Task" and .Payload.task_category == $category))))
    ] as $events
    | ($events | map(select(.EventName == "Create History Task")) | first) as $created
    | (($created.EventTime | secs) - 60) as $from
    | ([$created.EventTime, $created.Payload.task_key.scheduledTime] | max | secs + 60) as $to
    | "  created by \($created.Host) on range \($created.Payload.range_id), workflow \($created.WorkflowID)",
      ($events[] | select((.EventTime | secs) >= $from and (.EventTime | secs) <= $to)
        | "    \(.EventTime[11:23]) \(.EventName) \(.Host)"
          + (if .Payload.range_id then " range=\(.Payload.range_id)" else "" end)
          + (if .EventName == "Range Complete History Task"
             then " deleted [\(.Payload.inclusive_min_task_key | key), \(.Payload.exclusive_max_task_key | key))"
             else "" end))
  ' "$eventLogsFile"
}

function check_test_failure()
{
  local status=$?
  # Lost tasks come first: when tasks are lost, the test usually fails too, and the lost tasks are the cause.
  if [ -n "$missingDue" ]; then
    echo "LOST TASKS: $(echo "$missingDue" | wc -l) tasks were due before $cutoff but never ran." | tee -a "$testSummaryFile"
    if [ -n "$chaosSeed" ]; then
      echo "Chaos seed: $chaosSeed. Run again with HISTORY_SIMULATION_CHAOS_SEED=$chaosSeed for the same host stops and starts." | tee -a "$testSummaryFile"
    fi
    echo "Timelines of the first 10 (times are UTC):" | tee -a "$testSummaryFile"
    echo "$missingDue" | head -n 10 | while IFS='|' read -r shard category type taskID _ due; do
      echo "Shard $shard, $category task $taskID, type $type, due $due"
      print_lost_task_timeline "$shard" "$category" "$taskID"
    done | tee -a "$testSummaryFile"
    exit 1
  fi

  notCompleted=$(grep -a 'did not complete' test.log 2>/dev/null || true)
  if [ -n "$notCompleted" ]; then
    echo "WORKFLOWS NOT COMPLETED, but no task is missing from the events:"
    echo "$notCompleted"
    echo "Check test.log file for more details"
    exit 1
  fi

  faillog=$(grep -E '^(--- )?FAIL' -B 10 test.log 2>/dev/null || true)
  timeoutlog=$(grep 'test timed out' test.log 2>/dev/null || true)
  if [ -n "$faillog" ] || [ -n "$timeoutlog" ]; then
    echo 'TEST FAILED, no lost tasks found:'
    echo "Fail log: $faillog"
    echo "Timeout log: $timeoutlog"
    echo "Check test.log file for more details"
    exit 1
  fi

  if [ "$status" -ne 0 ]; then
    echo "TEST FAILED: run.sh exited with status $status before the checks, see the output above."
    exit "$status"
  fi

  echo "Passed"
}

trap check_test_failure EXIT

echo "Running the test $testCase"
DOCKERFILE_SUFFIX=$dockerFileSuffix docker compose \
  -f docker/github_actions/docker-compose-local-history-simulation.yml \
  run -e HISTORY_SIMULATION_CONFIG=$testCfg -e HISTORY_SIMULATION_CHAOS_SEED --rm --remove-orphans --service-ports --use-aliases \
  history-simulator \
  | grep -a --line-buffered "History New Event" \
  | sed "s/History New Event: //" \
  | jq . > "$eventLogsFile"

echo "---- Simulation Summary ----"

format_counts() {
  event_name="$1"
  header="$2"
  echo "$header:"

  jq -r --arg event "$event_name" '
    select(.EventName == $event) |
    "\(.ShardID)|\(.Payload.task_category)|\(.Payload.task_type)"
  ' "$eventLogsFile" | sort | uniq -c | sort -k2,2n -k3,3 -k4,4 | awk '
  BEGIN { last_shard = "__unset__" }
  {
    count = $1
    sub(/^[ \t]*[0-9]+[ \t]*/, "", $0)
    split($0, parts, "|")
    shard = parts[1]
    category = parts[2]
    type = parts[3]

    if (shard != last_shard) {
      print "ShardID: " shard
      last_shard = shard
    }
    printf "  TaskCategory: %s, TaskType: %s, Count: %d\n", category, type, count
  }'

  echo ""
}

format_counts "Create History Task" "Tasks created" | tee -a "$testSummaryFile"
format_counts "Execute History Task" "Tasks executed" | tee -a "$testSummaryFile"

# The last field is when the task is due: a timer at its scheduled time, any other task when it is created.
create_tasks=$(jq -r '
  select(.EventName == "Create History Task") |
    "\(.ShardID)|\(.Payload.task_category)|\(.Payload.task_type)|\(.Payload.task_key.taskID)|\(.Payload.task_key.scheduledTime)|\(if .Payload.task_category == "timer" then .Payload.task_key.scheduledTime else .EventTime end)"' "$eventLogsFile"
)

execute_tasks=$(jq -r '
  select(.EventName == "Execute History Task") |
    "\(.ShardID)|\(.Payload.task_category)|\(.Payload.task_type)|\(.Payload.task_key.taskID)|\(.Payload.task_key.scheduledTime)"' "$eventLogsFile"
)

missing=$(comm -23 \
  <(echo "$create_tasks" | cut -d '|' -f 1-5 | sort) \
  <(echo "$execute_tasks" | sort)
)

chaosSeed=$(jq -r 'select(.EventName == "Chaos Started") | .Payload.seed' "$eventLogsFile" | head -n 1)

# A task counts as lost if it never ran and was due before the last event. After chaos the cutoff is 2 minutes
# earlier, because a shard that moved in the last seconds may still be loading, and its due tasks are still in flight.
# scheduledTime and EventTime are UTC RFC3339 strings, so string comparison orders them.
margin=0
if [ -n "$chaosSeed" ]; then
  margin=120
fi
missingDue=""
if [ -s "$eventLogsFile" ]; then
  testEndTime=$(jq -r '.EventTime' "$eventLogsFile" | sort | tail -1)
  cutoff=$(jq -rn --arg last "$testEndTime" --argjson margin "$margin" '$last[0:19] + "Z" | fromdateiso8601 - $margin | todateiso8601')
  # Each line is a missing task with its due time appended.
  missingDue=$(awk -F'|' -v cutoff="$cutoff" '
    NR == FNR { due[$1 FS $2 FS $3 FS $4 FS $5] = $6; next }
    due[$0] != "" && due[$0] <= cutoff { print $0 FS due[$0] }' <(echo "$create_tasks") <(echo "$missing"))
fi

echo "Tasks that were created but not executed:" | tee -a "$testSummaryFile"
# Group and print nicely
echo "$missing" | sort -t '|' -k1,1n -k2,2 -k3,3n -k4,4n | awk -F'|' '
BEGIN { last_key = "__none__"; last_shard = "__none__"}
{
  shard = $1
  category = $2
  type = $3
  taskid = $4
  sched = $5

  key = shard "|" category "|" type
  if (key != last_key) {
    if (shard != last_shard) {
      print "ShardID: " shard
      last_shard = shard
    }
    print "  TaskCategory: " category ", TaskType: " type
    last_key = key
  }
  print "    TaskID: " taskid ", ScheduledTime: " sched
}' | tee -a "$testSummaryFile"


printf "\nResults are saved in %s\n" "$testSummaryFile"
printf "For further ad-hoc analysis, please check %s via jq queries\n" "$eventLogsFile"
printf "Visit http://localhost:3000/ to view Cadence History grafana dashboard\n"
