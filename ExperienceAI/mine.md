wss://experienceai.amii.lol/ws
351a6fb2e3498844c80bc7d82b83910e18fccd1db265c95bd6369bac0e785fb6


dotnet run --project .\ExperienceAI\ExperienceAI.csproj

Start-Process "$HOME\Desktop\Experience\ExperienceAI\bin\Release\net10.0-windows10.0.19041.0\ExperienceAI.exe" 


git push origin main

Get-Process ExperienceAI -ErrorAction SilentlyContinue |
    Stop-Process -Force

dotnet build .\ExperienceAI\ExperienceAI.csproj -c Release

cd .\EXPaiBr
npm run build

powershell -ExecutionPolicy Bypass -File .\native-host\Install.ps1

cd ..

Start-Process ".\ExperienceAI\bin\Release\net10.0-windows10.0.19041.0\ExperienceAI.exe"



systemctl reset-failed experienceai-deploy.service
systemctl start experienceai-deploy.service
systemctl start experienceai-deploy.timer

cat /var/lib/experienceai-deploy/commit

curl --retry 5 --retry-connrefused \
-fsS http://127.0.0.1:8080/healthz

tail -n 0 -f /var/log/experienceai-bridge/bridge.jsonl


- A smooth animated cursor moving toward its target.
- Small click ripples and subtle target highlights.
- One continuous task animation.
- Live progress showing what the agent is doing.
- Instant interruption when you take control.
- A compact floating command bar.
- Automatic collapse after successful completion.
- Expandable reasoning summaries and verified outcomes.