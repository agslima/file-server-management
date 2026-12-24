# Find What Is Using Space
df -h /
du -sh ~/* ~/.cache /tmp 2>/dev/null | sort -hr | head -n 15

docker system prune -a --volumes

go clean -cache -modcache -testcache 2>/dev/null || true

# Remove Temporary Files and Old Logs
sudo journalctl --vacuum-time=1d 2>/dev/null
# rm -rf /tmp/* ~/.cache/*
