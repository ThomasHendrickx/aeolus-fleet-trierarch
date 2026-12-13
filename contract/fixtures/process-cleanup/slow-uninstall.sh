#!/bin/bash
# A trierarch whose uninstall takes seconds, so a test's teardown is still running when a late command is launched.
if [ "$1" = uninstall ]; then exec sleep 4; fi
if [ "$1" = follow ]; then echo "$$" > "$HOME/late.pid"; exec sleep 600; fi
exit 0
