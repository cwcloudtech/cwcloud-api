#!/usr/bin/env bash

# where utils.py is
export PYTHONPATH="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/python${PYTHONPATH:+:${PYTHONPATH}}"
python "/functions/${1}.py" 2>&1
