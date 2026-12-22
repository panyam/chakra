```mermaid
flowchart LR
  D["Design<br/>the Runner loop"] --> H["Hook points<br/>inside one turn"]
  D --> C["Composition<br/>around the turn"]
  K["Constraints<br/>what every change keeps"] -.-> D
  K -.-> H
  K -.-> C
```

| Page | Covers |
|---|---|
| [Design](design.md) | the Runner loop and its seams |
| [Hook points](hooks.md) | where new behavior goes in a turn |
| [Composition](composition.md) | multi-agent over one Runner |
| [Constraints](constraints.md) | the invariants every change keeps |

Detail and history: [design docs](../../../DESIGN.md).
