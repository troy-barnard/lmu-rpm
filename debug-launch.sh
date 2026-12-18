#!/bin/bash
# Debug wrapper to test the launcher

set -x  # Print all commands

echo "Arguments received: $#"
for i in "$@"; do
  echo "  Arg: $i"
done

# Just execute the first argument as a test
if [ $# -gt 0 ]; then
  echo "Executing: $@"
  "$@"
else
  echo "No arguments provided"
fi
