#!/usr/bin/env bash
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

if [[ -z $(git ls-files -- '*.sh') ]]; then
  printf '%s\n' 'No tracked shell scripts; skipping Bash checks.'
else
  git ls-files -z -- '*.sh' | xargs -0 -r -n 1 bash -n --
  git ls-files -z -- '*.sh' | xargs -0 -r shellcheck --
  git ls-files -z -- '*.sh' | xargs -0 -r shfmt -d -i 2 -ci --
fi

if [[ -z $(git ls-files -- '*.bats') ]]; then
  printf '%s\n' 'No tracked Bats tests; skipping Bats.'
else
  git ls-files -z --format='./%(path)' -- '*.bats' | xargs -0 -r bats
fi
