#!/bin/bash
# Diagnostic script to check what processes are running

{
  echo "=== Current processes matching 'steam\|Le Mans\|proton\|lmu\|exe'"
  ps aux | grep -i "steam\|Le Mans\|proton\|lmu\|exe" | grep -v grep
  
  echo ""
  echo "=== Process tree"
  pstree -p | head -40
  
  echo ""
  echo "=== Wine processes specifically"
  ps aux | grep -i wine | grep -v grep
  
  echo ""
  echo "=== Files open by Proton processes"
  lsof -p $(pgrep -f 'proton|wineserver' | head -1) 2>/dev/null | grep -i "moza\|lmu\|serial" || echo "No matching open files"
  
} | tee /tmp/diagnostic-$(date +%s).log

echo "Diagnostic saved to /tmp/diagnostic-*.log"
