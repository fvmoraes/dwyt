# Relatório de evolução do produto — DWYT

> Histórico da evolução anterior. Consulte a [revisão incremental](review-validation.md)
> para as verificações atuais e as limitações que impedem considerar a Phase A
> integralmente concluída. Números, hashes de bundle e declarações de aceite abaixo
> descrevem o estado registrado na ocasião, não o estado atual completo.

Data: 2026-12-17 · Branch local `melhorias` (sem commit/push) · Base `13ce866`.
Sandbox e evidências temporárias: `/tmp/opencode/dwyt-evolution-m0IwZZic`.

## Escopo e método

Revisão técnica, funcional, arquitetural e visual do produto com evolução
incremental: cada mudança partiu de um teste ou captura que reproduzia o
problema, preservou arquitetura, funcionalidades e paleta, e foi validada com
o binário isolado em HOME/portas próprias. Nenhum serviço do usuário foi
reiniciado; nenhuma versão oficial foi alterada.

## Resultados por fase

| Fase | Tema | Resultado principal |
|------|------|---------------------|
| 01 | Baseline | 853 testes Go verdes antes de editar; inventário 366 arquivos |
| 02 | `.gitignore` | Convergência byte a byte em LF/CRLF/BOM/duplicatas; idempotente |
| 03 | Valor funcional | Matriz de fluxos confirmada contra rotas e controles |
| 04 | Dependências | `npm audit` 17→0; `govulncheck` 14→0; Go 1.26.12; RTK 1.4.0 (SHA-256) |
| 05 | Instalação | Headroom falha sem destruir instalação; `rtk init` com timeout; E2E seguro |
| 06 | Agentes/MCPs | `opencode.json` V2 oficial; configs atômicas; `pkill` global removido |
| 07 | UX | 5 resoluções capturadas antes/depois; violações axe mapeadas e zeradas |
| 08 | Visual | Design System completo (Inter + JetBrains Mono locais); paleta intacta |
| 09 | Cards | Resumo com métrica principal; grid fluido; teclado, estado e ações preservados |
| 10 | Telas | Setup em seções com resumo real; Sidebar/FileBrowser acessíveis; `/api` relativo |
| 11 | Métricas | `provenance` em todos os detalhes; sem fallback global; sessão com fonte |
| 12 | Eficiência | Instrução 3.444→2.576 B; `MeasureStartupTax` 228,9 µs→1,05 µs |
| 13 | Segurança | race limpo (970); identidade de processo verificada; pidfd para legado |
| 14 | Validação | Linux amd64 nativo completo; cross-compile 6 alvos sem execução |
| 15 | Consolidação | Relatório, plano e docs alinhados; dist versionado regenerado |
| UI-R | Redesign | 7 referências: hero, treemap, sparkline, NMI, Setup; axe 0 em 5 resoluções |
| PA | Native Memory Intelligence | Motor de memória em 3 níveis no `dwyt_obsidian` (ver changelog Unreleased e `plan/PHASE_A_NATIVE_MEMORY_INTELLIGENCE_REPORT.md`) |

## Redesign da interface (UI-R)

Sete referências aplicadas como Minimalist Technical Dashboard, mantendo a
paleta Catppuccin, PT/EN e todas as funcionalidades. **Refinamento final de
escala**: base 12px, métricas 16px (mono), paddings 10–12px, raio 6px —
densidade estilo terminal moderno, com o mesmo padrão validado nas cinco
resoluções obrigatórias (`shots-slim/`).

- **Tipografia local**: Inter (variável) e JetBrains Mono servidos pela mesma
  origem (`/fonts/*`, licença OFL incluída); `font-display: swap`, sem CDN.
- **Design System**: raio 6–8 px, bordas 1 px neutras, gap 12 px, padding
  12–16 px, escala tipográfica única, foco visível, `prefers-reduced-motion`,
  container queries nos cards.
- **Dashboard**: strip do projeto (nome, "Project overview", Protected, hash,
  release), tabs de janela reais, três tiles de tokens com legenda de
  proveniência (`Estimated tokens` / `Reported tokens` / `x% reduction ·
  reported`), card "Savings distribution" com treemap + legenda por ferramenta
  (só valores com fonte conhecida), Diagnostics com série temporal real
  (`/api/telemetry/timeseries`, buckets do ledger), rodapé com versão real e
  controle Expand/Collapse all.
- **Cards**: recolhidos com ícone + nome + status + métrica principal;
  expandidos em Overview (3 métricas), Analytics (taxa de compressão),
  Diagnostics (tiles do contrato v2) e Actions; Technical details aninhado.
- **Obsidian Native Memory Intelligence**: apenas capacidades implementadas —
  memória determinística (notas canônicas), compactação de sessões e ledger de
  recuperações MCP (contagem observada via backend); busca e criação reais
  preservadas em seções recolhíveis.
- **Setup**: Project (aberto, com FileBrowser em "Browse directory"), Tools
  (grid com check real + segmented Managed/External), AI Clients (linhas com
  check), Installation summary com contagens reais e ações Dashboard/Install.
- **Backend**: única adição foi o endpoint de série temporal (dados reais do
  ledger, testado) e a exposição de chamadas MCP observadas no detail Obsidian.

## Métricas antes/depois (medidas)

- Testes Go com `-race`: 853 → 970 (40 pacotes), todos verdes.
- `npm audit`: 17 alertas (2 críticos) → 0. `govulncheck` (alcançáveis): 14 → 0.
- Instrução gerenciada injetada em clientes: 3.444 B / 861 tokens estimados
  → 2.805 B / 702 tokens. A primeira redução (-25%, Fase 12) encolheu o bloco;
  a Fase A adicionou as 3 ferramentas de memória (+353 tokens de catálogo) e a
  linha de briefing/handoff/lint (+58 tokens de instrução), com gates
  congelados justificados (`TestStartupTaxBaseline`, orçamento 3.500 B).
- `BenchmarkMeasureStartupTax/schemas` (8×250 ms, mediana): 214 µs → 1,05 µs.
- `BenchmarkCompressionGate/large_compress`: 11,76 ms → 11,42–11,97 ms (pareado).
- Bundle web: 355,2 kB JS (gzip 108,7 kB) + 27,7 kB CSS (gzip 6,5 kB) +
  ~520 kB de fontes locais (cache de origem única); hash atual
  `index-ak1ylp-R.js` / `index-BAEumVAz.css`.
- Acessibilidade: axe 0 violations em 1920×768, 1920×1080, 1366×768,
  768×1024 e 390×844, PT/EN (dashboard e setup).
- E2E integrado: ciclo completo em sandbox isolada (instalar, registrar,
  MCP stdio, trocar/restaurar projeto, reiniciar daemon).

## Honestidade das métricas

- Todo `ToolDetail` expõe `provenance` por métrica; o frontend distingue
  observado (`123`), estimado (`~123`) e não medido (`-`). Zero sem fonte é `-`.
- RTK: `gain` lido em JSON; projeto sem `.rtk` não herda total global.
- Janela sem registro zera contadores em vez de exibir lifetime.
- Sessão e modelos exportam proveniência; cache do provedor nunca é atribuído
  ao DWYT. `dwyt bench --json` mantém `claim_allowed=false`.
- A série temporal mostra ausência como ausência (bucket vazio = zero real,
  com nota explicativa quando o ledger não está disponível).

## Processos e segurança

- `dwyt stop`/restart sem `pkill -f "dwyt.*daemon"`; apenas PIDs com
  identidade de executável e token de início verificados são sinalizados.
- Daemon legado sem registro é localizado por `exe`+`cmdline`+`DWYT_HOME`
  exatos sob `pidfd` (Linux); outros SOs não matam por padrão (lacuna
  registrada).
- Configs JSON de MCP atômicas (temp+rename, modo preservado, puladas quando
  idênticas). Instalador Headroom publica wrapper por rename somente após
  sucesso.

## Limitações

- Linux amd64 nativo completo. macOS, Windows e ARM: compilação cruzada e vet
  de testes apenas — nenhuma execução funcional nessas plataformas.
- Downloads validados com metadados oficiais em sandbox; SHA-256, sem
  verificação de assinatura independente.
- Auditorias por subagentes foram interrompidas por limite de uso; áreas
  retomadas e fechadas nesta sessão com testes próprios.
- Economia líquida de tokens permanece sem alegação: cobertura de catálogo 2/3
  e ausência de telemetria real no sandbox; `deriveNetSavings` recusa parciais.

## Reprodução

```sh
cd core
go test -race ./...
go test -tags integration -run TestDWYTE2E ./test
go test ./internal/integrate -run '^(TestDocumentation|TestActiveDocumentation)'
bash test/install-lifecycle.sh "$PWD"
cd web && npm ci && npm run lint && npm run build
node test/dashboard.mjs   # com DWYT_TEST_URL do daemon isolado
govulncheck ./... && (cd web && npm audit)
```
