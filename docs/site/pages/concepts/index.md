```mermaid
flowchart LR
  D["Design<br/>the Runner loop"] --> H["Hook points<br/>inside one turn"]
  D --> C["Composition<br/>around the turn"]
  D --> M["Memory flow<br/>across turns"]
  D --> S["Server state<br/>who holds what"]
  C --> W["Workflow patterns<br/>turns in code"]
  K["Constraints<br/>what every change keeps"] -.-> D
  K -.-> H
  K -.-> C
```

| Page | Covers |
|---|---|
| [Design](design.md) | the Runner loop and its seams |
| [Hook points](hooks.md) | where new behavior goes in a turn |
| [Composition](composition.md) | multi-agent over one Runner |
| [Memory flow](memory-flow.md) | what a turn remembers, and from where |
| [Server state](server-state.md) | which side holds each piece of state |
| [Workflow patterns](workflows.md) | chains, routers and fan-out in plain Go |
| [Constraints](constraints.md) | the invariants every change keeps |

Each page links to its full design doc for detail and history.
