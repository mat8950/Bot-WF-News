#!/bin/bash
echo "Building Warframe Bot Suite..."

echo ""
echo "Building Archon Hunt Bot..."
cd archon-hunt-bot
go build -o archon-hunt-bot
cd ..

echo ""
echo "Building Hotfix Bot..."
cd hotfix-bot
go build -o hotfix-bot
cd ..

echo ""
echo "Building Invasion Bot..."
cd invasion-bot
go build -o invasion-bot
cd ..

echo ""
echo "Building Fissures Bot..."
cd fissures-bot
go build -o fissures-bot
cd ..

echo ""
echo "Building Arbitration Bot..."
cd arbitration-bot
go build -o arbitration-bot
cd ..

echo ""
echo "Building Void Trader Bot..."
cd voidtrader-bot
go build -o voidtrader-bot
cd ..

echo ""
echo "Building Sortie Bot..."
cd sortie-bot
go build -o sortie-bot
cd ..

echo ""
echo "Building Reset Bot..."
cd reset-bot
go build -o reset-bot
cd ..

echo ""
echo "Building Weekly Bot..."
cd weekly-bot
go build -o weekly-bot
cd ..

echo ""
echo "Building Watchdog Bot..."
cd watchdog-bot
go build -o watchdog-bot
cd ..

echo ""
echo "Building Orchestrator..."
cd orchestrator
go build -o orchestrator
cd ..

echo ""
echo "Build complete! All 10 bots ready."
echo ""
echo "To run: ./orchestrator/orchestrator"