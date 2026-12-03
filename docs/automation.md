# Investor automation overview

This is the intended workflow from a research idea to a paper trial and back into research.

```mermaid
flowchart TD
    A["Investor develops a hypothesis"] --> B["Trader backtests a strategy version"]
    B --> C["Investor reviews and archives the evidence"]
    C --> D{"Evidence supports a paper trial?"}
    D -->|Revise| A
    D -->|Set aside| S["Keep findings for future research"]
    D -->|Recommend| E{"Owner approves the paper trial?"}
    E -->|Defer| S
    E -->|Approve| F["Owner activates the version in Trader"]
    F --> G["Trader runs the strategy on current data"]
    G --> H{"Order passes Trader's risk checks?"}
    H -->|Yes| I["Execute in simulation or at a paper broker"]
    H -->|No| J["Trader records the rejection"]
    I --> K["Investor journals and reviews outcomes"]
    J --> K
    K --> A
```

## Who does what

| Owner | Responsibility |
| --- | --- |
| Investor | Uses market data, indicators, and scanners to find opportunities. Develops hypotheses, requests tests, reviews evidence, and recommends whether to start or end a paper trial. |
| Strategies repository | Defines versioned rules for entries, stops, and exits. Trader runs those rules in backtests and approved paper trials. |
| Trader and paper broker | Trader supplies historical and current market data, runs backtests, and applies sizing and risk rules. Trader simulates execution or sends approved orders to the paper broker. Trader tracks account balance, P&L, positions, trades, and margin, and broker events such as margin calls. |
| Portfolio repository | Holds the finalized backtest and walk-forward evidence for later review. |
| Owner | Approves and activates a specific strategy version on a paper account. Trader handles individual orders automatically. |

Instruments have historical data for testing and current data for scanning and paper trials. Research starts with forex. Stocks, futures, and crypto fit the same model as data and execution support are added.

Investor's research journal links the hypothesis and recommendation to the archived evidence and records paper outcomes from Trader. Those outcomes inform the next hypothesis or a recommendation to end the trial.

See the [paper-trading policy](paper-trading-policy.md) and the [Portfolio evidence guide](portfolio.md).
