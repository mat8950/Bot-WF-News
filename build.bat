@echo off
echo Building Warframe Bot Suite...

echo.
echo Building Archon Hunt Bot...
cd archon-hunt-bot
go build -o archon-hunt-bot.exe
cd ..

echo.
echo Building Hotfix Bot...
cd hotfix-bot
go build -o hotfix-bot.exe
cd ..

echo.
echo Building Invasion Bot...
cd invasion-bot
go build -o invasion-bot.exe
cd ..

echo.
echo Building Fissures Bot...
cd fissures-bot
go build -o fissures-bot.exe
cd ..

echo.
echo Building Arbitration Bot...
cd arbitration-bot
go build -o arbitration-bot.exe
cd ..

echo.
echo Building Void Trader Bot...
cd voidtrader-bot
go build -o voidtrader-bot.exe
cd ..

echo.
echo Building Sortie Bot...
cd sortie-bot
go build -o sortie-bot.exe
cd ..

echo.
echo Building Reset Bot...
cd reset-bot
go build -o reset-bot.exe
cd ..

echo.
echo Building Weekly Bot...
cd weekly-bot
go build -o weekly-bot.exe
cd ..

echo.
echo Building Watchdog Bot...
cd watchdog-bot
go build -o watchdog-bot.exe
cd ..

echo.
echo Building Orchestrator...
cd orchestrator
go build -o orchestrator.exe
cd ..

echo.
echo Build complete! All 10 bots ready.
echo.
echo To run: orchestrator\orchestrator.exe
pause