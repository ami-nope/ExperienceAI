# ExperienceAI Deploy Commands

### 1. Windows (single command)
Commits & pushes (excluding `latestlogs.md`), stops running app, rebuilds ExperienceAI + EXPaiBr + native host, checks local models, and relaunches:

```powershell
powershell -ExecutionPolicy Bypass -File C:\Users\amiya\Desktop\Experience\scripts\Update-Windows.ps1
```

### 2. Server (`root@vps-y636`) (single command)
Deploys the latest pushed commit, checks `/healthz`, and tails live logs:

```bash
deploy-experienceai
```

### 3. Browser (manual)
Open `chrome://extensions` (or `edge://extensions` / `brave://extensions`) and click **Reload** on **EXPaiBr** (`C:\Users\amiya\Desktop\Experience\EXPaiBr\dist`).

---

### One-time VPS setup
Run this once from Windows PowerShell to install `deploy-experienceai` on the server:

```powershell
Get-Content -Raw C:\Users\amiya\Desktop\Experience\scripts\deploy-server.sh | ssh root@vps-y636 "tr -d '\r' > /usr/local/bin/deploy-experienceai && chmod +x /usr/local/bin/deploy-experienceai"
```

Or run the server script directly from Windows PowerShell without installing it on the VPS:

```powershell
Get-Content -Raw C:\Users\amiya\Desktop\Experience\scripts\deploy-server.sh | ssh -t root@vps-y636 "tr -d '\r' | bash"
```
