"""Inspect Android metadata declarations only; never package or execute game code."""
import argparse
import importlib.util
import json
from pathlib import Path
import sys

sys.dont_write_bytecode = True
source = Path(__file__).resolve().parents[2] / "offlinehelper-lsposed/tools/inspect_declarations.py"
spec = importlib.util.spec_from_file_location("declaration_reader", source)
reader = importlib.util.module_from_spec(spec)
spec.loader.exec_module(reader)
reader.TARGETS = {
    "Domain", "DomainLotteryShop", "DomainLotteryShopRepository", "DomainActiveLotteryShopRepository",
    "DomainGamelibProduct", "DomainGamelibProductRepository", "MasterGamelibProduct", "Product",
    "DomainSideEvent", "DomainSideEventRepository", "DomainScoreAttackEvent", "DomainScoreAttackEventRepository",
    "DomainEventPickUp", "DomainEventPickUpRepository", "DomainWaveBattle", "DomainWaveBattleRepository",
    "DomainDimension", "DomainDimensionRepository", "DomainStoryHardModeEx", "DomainStoryHardModeExRepository",
    "DomainWaveBattleRankingEvent", "DomainWaveBattleRankingEventRepository", "WaveBattleTopState",
    "DomainRelease", "DomainReleaseRepository", "DomainShop", "DomainShopRepository", "DomainShopItem",
    "DomainShopItemRepository", "DomainLimitedExchangeShop", "DomainLimitedExchangeRepository", "DomainSeason",
    "DomainSeasonRepository", "DomainTimeRepository", "DeltaCommController", "UWRServerRequest",
    "DomainBlocker", "DomainBlockerRepository", "DomainSubscriptionRepository", "DomainSubscriptionStatusRepository",
    "LuaMethod", "PaymentImplAndroid", "Payment", "HCShopSubscriptionState", "UIHcShopWithSubscriptionPresenter",
    "UIHcShopSubscriptionPresenter", "MonthlyMissionTopState", "HcShopStateModule", "HcShopMonthlyMissionState",
    "DomainHcShopSubscriptionRepository",
}

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dump", type=Path)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    rows = reader.inspect(args.dump)
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(rows, ensure_ascii=False, indent=2), encoding="utf-8")
    for name, row in rows.items():
        print(name, row["assembly"], "line", row["line"])
