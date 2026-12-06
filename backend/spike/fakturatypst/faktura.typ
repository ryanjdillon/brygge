// BRY-738 design spike: faktura / kreditnota layout in Typst.
// Spike only. Data comes from data.json in the compile root; every amount
// and date arrives pre-formatted from Go, so this file only lays out text.

#let d = json("data.json")

// Palette: slate neutrals (outward-facing surface) and one club accent,
// which defaults to Brygge harbour teal-600.
#let accent = rgb(d.at("accent", default: "#0e7c7b"))
#let ink = rgb("#0f172a")    // slate-900
#let body-ink = rgb("#1e293b") // slate-800
#let muted = rgb("#475569")  // slate-600
#let faint = rgb("#64748b")  // slate-500
#let hair = rgb("#e2e8f0")   // slate-200
#let wash = rgb("#f8fafc")   // slate-50

#let mono(body) = text(font: "DejaVu Sans Mono", size: 0.9em, weight: 400, body)
#let eyebrow(body) = text(size: 7pt, weight: 600, fill: faint, tracking: 0.08em, upper(body))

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
      (s.name, "Org.nr. " + s.org_number, s.address_line, s.at("website", default: ""), s.at("email", default: ""))
        .filter(x => x != "")
        .join(" · "),
      align(right, pages-label),
    )
  },
)
// Tabular figures only where numbers line up (amounts, dates); Inter's tnum
// also widens hyphens, so it is not set globally.
#set text(font: "Inter", size: 9.5pt, fill: body-ink, lang: "nb")
#let tab(body) = text(number-width: "tabular", body)
#set par(leading: 0.55em)

// ---- Letterhead and window zone: fixed height so the buyer block always
// lands in the envelope window (page x 25 mm, y 50 mm, 85 x 40 mm).
#block(width: 100%, height: 77mm, {
  grid(
    columns: (auto, 1fr, auto),
    column-gutter: 4mm,
    align: (horizon, horizon, top + right),
    if d.at("logo", default: none) != none { image(d.logo, height: 15mm) },
    {
      text(size: 13pt, weight: 700, fill: ink, s.name)
      linebreak()
      text(size: 8.5pt, fill: muted)[Org.nr. #s.org_number \ #s.address_line]
    },
    {
      text(size: 22pt, weight: 700, fill: ink, tracking: -0.01em, d.title)
      linebreak()
      text(size: 9pt, fill: muted)[Nr. #d.number]
    },
  )

  // Return address: the small line at the top of the window (DIN 5008).
  place(top + left, dy: 31mm, text(size: 6.5pt, fill: faint)[#s.name, #s.address_line])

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
      ..d.facts.map(f => (text(fill: faint, f.label), align(right, if f.at("mono", default: false) { mono(f.value) } else { f.value }))).flatten(),
    )
  }))
})

// ---- Summary: what to pay, by when, where.
#let stat(label, value, big: false) = {
  eyebrow(label)
  v(1.2mm)
  if big { text(size: 15pt, weight: 700, fill: ink, value) } else { text(size: 10.5pt, weight: 600, fill: ink, value) }
}

#block(
  width: 100%,
  fill: wash,
  stroke: (left: 2.5pt + accent, rest: 0.5pt + hair),
  radius: (right: 1.5mm),
  inset: (left: 6mm, right: 5mm, y: 4.5mm),
  {
    let sm = d.summary
    grid(
      columns: sm.stats.map(_ => auto),
      column-gutter: 9mm,
      ..sm.stats.enumerate().map(((i, st)) => stat(st.label, if st.at("mono", default: false) { mono(st.value) } else { st.value }, big: i == 0)),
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
  },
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

#v(1fr)
#if d.at("closing", default: "") != "" {
  text(size: 8.5pt, fill: muted, d.closing)
}
