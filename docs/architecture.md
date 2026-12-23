# Architecture

## Layers
- Data: ingest, parser, store.
- Domain: trace, filter.
- Presentation: theme, ui.

## Layout (create packages only when needed)

    cmd/tracepipe/main.go
    internal/
      ingest/    stdin.go files.go multiline.go ansi.go
      parser/    json.go normalize.go aliases.go
      store/     ringbuffer.go index.go store.go
      trace/     model.go tree.go timeline.go critical_path.go
      filter/    search.go expression.go levels.go
      theme/     theme.go palettes.go styles.go
      demo/      generator.go
      ui/        app.go layout.go keys.go
        components/table|waterfall|inspector|sparkline/
        overlays/  help.go service_picker.go command_palette.go (only if needed)
    testdata/

## Dependency rules
- Domain packages do not import Bubble Tea, Bubbles or Lip Gloss.
- Components use domain models and never compute domain logic.
- Components never import the root ui package.
- app.go only coordinates: init, key routing, app state, resize, layout, data delivery, composing the view.

## Components
- Split into model.go, render.go, styles.go; add navigation.go or timeline.go when useful.
- Own local state, keep it across layout changes, handle resize, testable on their own.

## Performance
- View() is deterministic. Cache derived data.
- Never rebuild trace trees during render.
- Virtualize large lists. Batch UI updates on a tick.
- Bounded buffers with a defined overflow policy; count anything dropped and show it.
