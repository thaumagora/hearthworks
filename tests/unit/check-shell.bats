#!/usr/bin/env bats

setup() {
  helper="$(cd "$BATS_TEST_DIRNAME/../../scripts/ci" && pwd)/check-shell.sh"
  fixture="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$fixture"
  cd "$fixture"
  git init -q
}

@test "shell validation accepts a clean tracked script" {
  printf '%s\n' '#!/usr/bin/env bash' 'printf "%s\n" hello' > example.sh
  git add example.sh
  run "$helper"
  [ "$status" -eq 0 ]
}

@test "shell validation rejects a syntax error" {
  printf '%s\n' '#!/usr/bin/env bash' 'if then' > invalid.sh
  git add invalid.sh
  run "$helper"
  [ "$status" -ne 0 ]
  [[ "$output" == *"syntax error"* ]]
}
