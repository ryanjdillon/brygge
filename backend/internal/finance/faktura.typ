// Faktura and kreditnota layout (BRY-738, BRY-739). GeneratePDF writes this
// file, data.json and the optional logo.* and qr.svg into a private temp root
// and runs `typst compile`. Every amount, date and label arrives formatted
// from Go (faktura_view.go), so this file only lays out text. Values are
// read with json(): they are strings, never evaluated as markup.

#let d = json("data.json")

// Palette: slate neutrals and one club accent (default Brygge harbour teal).
#let accent = rgb(d.accent)
#let ink = rgb("#0f172a")      // slate-900
#let body-ink = rgb("#1e293b") // slate-800
#let muted = rgb("#475569")    // slate-600
#let faint = rgb("#64748b")    // slate-500
#let hair = rgb("#e2e8f0")     // slate-200
#let wash = rgb("#f8fafc")     // slate-50

#let mono(body) = text(font: "DejaVu Sans Mono", size: 0.9em, weight: 400, body)
#let eyebrow(body) = text(size: 7pt, weight: 600, fill: faint, tracking: 0.08em, upper(body))
#let value-of(f) = if f.at("mono", default: false) { mono(f.value) } else { f.value }

#let s = d.seller
#let pages-label = context {
  let n = counter(page).final().first()
  if n > 1 [Side #counter(page).display() av #n]
}

#set document(title: d.title + " " + d.number, author: s.name)
#set page(
  paper: "a4",
  margin: (left: 25mm, right: 20mm, top: 15mm, bottom: 26mm),
  footer: {
    set text(size: 7.5pt, fill: faint)
    line(length: 100%, stroke: 0.5pt + hair)
    v(-1mm)
    grid(
      columns: (1fr, auto),
      column-gutter: 6mm,
      d.footer.join(" · "),
      align(right, pages-label),
    )
  },
)
// Tabular figures only where numbers line up (amounts, dates); Inter's tnum
// also widens hyphens, so it is not set globally.
#set text(font: "Inter", size: 9.5pt, fill: body-ink, lang: "nb")
#let tab(body) = text(number-width: "tabular", body)
#set par(leading: 0.55em)

// ---- Letterhead and window zone: fixed height, so the buyer block always
// lands in the left envelope window (DIN 5008 B: x 20-25 mm, y 50 mm).
#block(width: 100%, height: 77mm, {
  grid(
    columns: (auto, 1fr, auto),
    column-gutter: 4mm,
    align: (horizon, horizon, top + right),
    if d.at("logo", default: none) != none { image(d.logo, height: 15mm) },
    {
      text(size: 13pt, weight: 700, fill: ink, s.name)
      for l in s.lines { linebreak(); text(size: 8.5pt, fill: muted, l) }
    },
    {
      text(size: 22pt, weight: 700, fill: ink, tracking: -0.01em, d.title)
      linebreak()
      text(size: 9pt, fill: muted, "Nr. " + d.number)
    },
  )

  // Return address: the small line at the top of the window (DIN 5008).
  if d.return_address != "" {
    place(top + left, dy: 31mm, text(size: 6.5pt, fill: faint, d.return_address))
  }

  // Buyer block (window field).
  place(top + left, dy: 36mm, block(width: 85mm, height: 38mm, clip: true, {
    let b = d.buyer
    text(size: 10.5pt, weight: 600, fill: ink, b.name)
    for l in b.lines { linebreak(); text(size: 10pt, l) }
  }))

  // Document facts, right column.
  place(top + left, dx: 100mm, dy: 36mm, block(width: 65mm, {
    set text(size: 9pt)
    grid(
      columns: (1fr, auto),
      row-gutter: 2.4mm,
      ..d.facts.map(f => (text(fill: faint, f.label), align(right, value-of(f)))).flatten(),
    )
  }))
})

// ---- Summary: what to pay, by when, where (or that nothing is owed).
// Tabular figures, as in the lines table: with proportional ones a narrow
// "1" makes "1 000,64 kr" read as "1000,64 kr".
#let stat(label, value, big: false) = {
  eyebrow(label)
  v(1.2mm)
  if big { text(size: 15pt, weight: 700, fill: ink, tab(value)) } else { text(size: 10.5pt, weight: 600, fill: ink, tab(value)) }
}

#let summary-body = {
  let sm = d.summary
  grid(
    columns: sm.stats.map(_ => auto),
    column-gutter: 9mm,
    ..sm.stats.enumerate().map(((i, st)) => stat(st.label, value-of(st), big: i == 0)),
  )
  if sm.at("message", default: "") != "" {
    v(3mm)
    text(size: 9pt, fill: body-ink, sm.message)
  }
  if sm.at("kid_note", default: none) != none {
    v(3mm)
    line(length: 100%, stroke: 0.5pt + hair)
    v(1.5mm)
    text(size: 8.5pt, fill: muted)[#text(weight: 600, fill: body-ink, sm.kid_note.title) #sm.kid_note.text]
  }
}

#block(
  width: 100%,
  fill: wash,
  stroke: (left: 2.5pt + accent, rest: 0.5pt + hair),
  radius: (right: 1.5mm),
  inset: (left: 6mm, right: 5mm, y: 4.5mm),
  if d.at("qr", default: none) != none {
    grid(
      columns: (1fr, auto),
      column-gutter: 6mm,
      summary-body,
      align(center, {
        image(d.qr.file, width: 24mm)
        v(-0.5mm)
        text(size: 7.5pt, weight: 600, fill: ink, d.qr.label)
        linebreak()
        text(size: 7pt, fill: muted, d.qr.hint)
      }),
    )
  } else { summary-body },
)

#v(8mm)

// ---- Lines. Quantity and unit price only show when some line needs them.
#let show-qty = d.lines.any(l => l.qty != "1")
#let cols = if show-qty { (1fr, auto, auto, auto) } else { (1fr, auto) }
#let head = if show-qty { ("Beskrivelse", "Antall", "Pris", "Beløp") } else { ("Beskrivelse", "Beløp") }

#table(
  columns: cols,
  stroke: (x, y) => if y == 1 { (top: 0.8pt + ink) } else if y > 1 { (top: 0.5pt + hair) },
  inset: (x, y) => (left: if x > 0 { 7mm } else { 0pt }, right: 0pt, y: 2.6mm),
  align: (x, y) => if x == 0 { left + top } else { right + top },
  table.header(..head.map(eyebrow)),
  ..d.lines.map(l => {
    let desc = {
      l.description
      if l.at("sub", default: "") != "" { linebreak(); text(size: 8.5pt, fill: muted, l.sub) }
    }
    if show-qty { (desc, tab(l.qty), tab(l.unit), tab(l.amount)) } else { (desc, tab(l.amount)) }
  }).flatten(),
  table.hline(stroke: 0.8pt + ink),
)
#v(-1mm)
#grid(
  columns: (1fr, auto),
  column-gutter: 7mm,
  align: (right, right),
  text(weight: 600, fill: ink, d.total_label), text(size: 11pt, weight: 700, fill: ink, tab(d.total)),
)
// ---- Credit deducted from the faktura (BRY-749): one row per credit
// note, then the net to pay.
#let deductions = d.at("deductions", default: ())
#if deductions.len() > 0 {
  v(1.5mm)
  grid(
    columns: (1fr, auto),
    column-gutter: 7mm,
    row-gutter: 2mm,
    align: (right, right),
    ..deductions.map(x => (text(fill: ink, x.label), text(fill: ink, tab(x.amount)))).flatten(),
  )
  v(1mm)
  line(length: 100%, stroke: 0.8pt + ink)
  v(-1mm)
  grid(
    columns: (1fr, auto),
    column-gutter: 7mm,
    align: (right, right),
    text(weight: 600, fill: ink, d.due_label), text(size: 11pt, weight: 700, fill: ink, tab(d.due)),
  )
}

#v(1fr)
#if d.at("closing", default: "") != "" {
  text(size: 8.5pt, fill: muted, d.closing)
}
