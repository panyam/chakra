#!/bin/sh
# Installs the pre-commit hook. It runs the tests before each commit.
set -e
mkdir -p .git/hooks
printf '#!/bin/sh\nexec go test ./...\n' > .git/hooks/pre-commit
chmod +x .git/hooks/pre-commit
echo "installed .git/hooks/pre-commit"
