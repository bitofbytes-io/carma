# Carma interface

## Scenic

Home remembers the vehicle you choose in the menu above the title. Your
choice follows your account across devices. A link to another vehicle or a
receipt leaves your choice alone. If your choice is missing or archived,
Home opens the first active vehicle by nickname. The vehicle menu also lets
you add a vehicle or restore one from the archive.

- **Home** shows mileage, recent service and upcoming work for one vehicle.
  Use the pencil to record a reading. The bell links to reminders and recalls
  for all active vehicles. Expand the household forecast for the next year.
- **Records** and **Costs** each have an **All vehicles** option in the
  vehicle menu. Combined history includes archived vehicles. Costs shows
  year-to-date and all-time owner payments for each vehicle and in total.
- **Records** shows the filtered count and total, service details, and receipt
  links. Search uses the last applied filters. Use Apply to change several
  filters or the sort order together. On phones, selecting a row opens the full record.
  Export keeps the current search, sorting, and filters.
- **Schedule** lists upcoming work in order of urgency. Select a reminder to
  see its intervals, log that service, or edit or snooze it. The Reminders
  tab contains the full controls, including paused and snoozed reminders.
- **Costs** separates spending, the next twelve months of expected service,
  and separate comparisons for the extended warranty and maintenance package.

### Covers

Add or edit a vehicle to preview a cover. Automatic matches the normalized
year, make, and model to the local catalog in `internal/ui/scenic.go`.
The catalog also recognizes the E-Class with an E450 trim. The saved original
remains available in Vehicle details when an illustration is displayed.

For a custom illustration, enter the vehicle details, paint color, and setting,
then copy the image prompt into an image generator. Only appearance fields
are used in the prompt. Upload the resulting wide photo and save the vehicle.
A 3:1 image with the car on the right leaves space for the title.

### Plan comparisons

In **Edit vehicle**, each plan has its own purchase price, start date, end
date and mileage limit. A blank limit leaves that boundary open. Enter
the last covered odometer reading. For example, 60,000 mi means coverage
through 60,000 on the dash. Coverage ends when either the end date or
mileage limit passes. The final day and the final mile both count.

**Costs → Plans** uses the vehicle’s latest known odometer for current
status and remaining miles. Without a reading, mileage is unknown. Savings
use each service’s own date and odometer so expiration preserves earlier
savings. If the plan has a mileage limit and a record lacks mileage, the
comparison is marked partial. Expand **Add service mileage** to edit the
excluded records. They still count toward ordinary spending.

The extended warranty
covers repair records. The maintenance package covers maintenance records.
Choose the work type separately from the service type. For a mixed visit,
log two records and divide the bill between them. The owner cost includes
any deductible. Use $0 for a fully covered visit and enter the value of the
work the plan covered. Log again keeps the work type and leaves the payment
blank. Changing the type of a saved record moves its payment to that plan.

Existing records remain **Unclassified** until edited. Existing warranty
payments still count in the warranty comparison. Other unclassified records
remain in ordinary spending. Use **Records → Filters** to find either type or
unclassified work. CSV and XLSX include work type and both payment columns.
Spending, forecasts, cost per mile and export totals use only the owner's cost.
Shop warranty expiration dates and mileage limits stay separate.

**Costs → Plans** includes matching work inside each coverage window through
the household date, independent of record filters. Each year with activity shows
owner costs, logged payments, and cumulative payments minus the one-time price.
For example, a $1,500 plan that pays $1,280 in one year and $365 the next
moves from $220 below break-even to $145 in net savings.

The estimated cost without coverage is the sum of both shares of the same
bills. A missing service cost marks the owner total partial and leaves the
comparison totals blank. A missing plan price leaves net savings unknown.
Coverage dates restrict the comparison only. The user enters actual payments
from the invoice, and a blank payment adds nothing.

## Original wireframes

These early design concepts predate Scenic. The following notes describe the
original layout and its interaction patterns.

- [01-garage-dashboard.png](mockups/01-garage-dashboard.png)
- [02-vehicle-detail.png](mockups/02-vehicle-detail.png)
- [03-add-record.png](mockups/03-add-record.png)
- [04-reminders-settings.png](mockups/04-reminders-settings.png)

The reminders mockup includes Fuel and Reports, both outside the [original scope](PRD.md).

## Navigation model

```
Login ──> Garage (dashboard)
             ├──> Vehicle detail ──> Add/Edit record ──> Record detail
             │        ├──> Reminders settings
             │        └──> Export (CSV download)
             └──> Add vehicle
```

Top bar on every page: Carma wordmark (links to garage), vehicle switcher dropdown,
user avatar menu (sign out).

## User flows

### First login and vehicle setup

```mermaid
flowchart TD
  A[Visit carma.bitofbytes.io] --> B{Session cookie valid?}
  B -->|no| C[Login page: Sign in with Google]
  C --> D[Google OIDC consent]
  D --> E{Email on allowlist and verified?}
  E -->|no| F[Friendly rejection page]
  E -->|yes| G[Upsert user, create session, set cookie]
  G --> H{Garage empty?}
  B -->|yes| H
  H -->|yes| I[Empty state: Add your first vehicle]
  I --> J[Vehicle form: nickname, year/make/model, VIN, plate, current odometer, photo]
  J --> K[Garage dashboard with vehicle card]
  H -->|no| K
```

### Log a service with a receipt

```mermaid
flowchart TD
  A[Garage dashboard] --> B[Open vehicle detail]
  B --> C[Add Record]
  C --> D["Form: date, service type, odometer, cost, vendor, notes, receipt file(s)"]
  D --> E{Server validates}
  E -->|"bad file type / too large / missing fields"| D
  E -->|ok| F[Insert record + store receipts on NFS]
  F --> G[Records table updates - HTMX partial]
  G --> H[Matching reminder baseline resets automatically]
```

### Reminder lifecycle

```mermaid
flowchart TD
  A[Reminders settings: oil change every 6 mo / 5000 mi] --> B[Reminder enabled]
  B --> S[Snapshot creation date and current odometer for the first cycle]
  S --> C{Daily evaluation and page render}
  C -->|"within 30 days / 500 miles"| D[Due soon - amber on dashboard]
  C -->|"past date or mileage threshold"| E[Overdue - red on dashboard]
  E --> F{Email sent in last 30 days?}
  F -->|no| G[Send email, log notification]
  F -.->|yes| H[Wait]
  D --> I[User logs matching record]
  E --> I
  I --> J[Baseline resets - reminder back to OK]
```

### Export

```mermaid
flowchart TD
  A[Vehicle detail or All Records view] --> B[Apply search / type / date filters]
  B --> C[Click Export CSV]
  C --> D[Server re-runs the exact filtered query]
  D --> E[Streams carma-outback-2026-07-31.csv download]
  B --> X[Click Export XLSX]
  X --> Y[Server lists the history query with the same filters]
  Y --> Z[Streams one sheet per vehicle as .xlsx]
```

## Screen wireframes

### 1. Garage dashboard (`/`)

```
┌──────────────────────────────────────────────────────────────┐
│ CARMA                                    [All Vehicles ▾] (D)│
├──────────────────────────────────────────────────────────────┤
│  Needs attention                                             │
│  ┌────────────────────────────────────────────────────────┐  │
│  │ ● OVERDUE   Outback   Oil change    7 mo ago / 5,410 mi│  │
│  │ ● DUE SOON  Tacoma    Tire rotation ~400 mi remaining  │  │
│  └────────────────────────────────────────────────────────┘  │
│                                                              │
│  Garage                                       [+ Add vehicle]│
│  ┌──────────────────┐  ┌──────────────────┐                  │
│  │ [photo]          │  │ [photo]          │                  │
│  │ Dan's Outback    │  │ Tacoma           │                  │
│  │ 2019 Subaru      │  │ 2021 Toyota      │                  │
│  │ 62,410 mi        │  │ 38,120 mi        │                  │
│  │ Last: oil change │  │ Last: inspection │                  │
│  │   Jun 12, 2026   │  │   May 3, 2026    │                  │
│  └──────────────────┘  └──────────────────┘                  │
└──────────────────────────────────────────────────────────────┘
```

### 2. Vehicle detail (`/vehicles/{id}`)

```
┌──────────────────────────────────────────────────────────────┐
│ CARMA                                    [Outback ▾]      (D)│
├──────────────────────────────────────────────────────────────┤
│ Dan's Outback - 2019 Subaru Outback        [Edit] [Reminders]│
│ 62,410 mi · VIN 4S4BS...  · ABC-1234                         │
├───────────────────────────────┬──────────────────────────────┤
│ Records      [+ Add record]   │ Reminders                    │
│ [search….] [Type ▾] [Dates ▾] │ ● Oil change     OVERDUE     │
│ [Export CSV] [XLSX]           │   6 mo / 5,000 mi            │
│ ┌───────────────────────────┐ │ ○ Tire rotation  ok          │
│ │ Date▾   Type     Mi   Cost│ │   7,500 mi                   │
│ │ 6/12/26 Oil chg 62410  $89│ │ ○ Cabin filter   ok          │
│ │ 3/02/26 Tires   60110 $612│ │   12 mo                      │
│ │ 1/15/26 Wipers  58900  $34│ │                              │
│ │ …                      📎 │ │ [Manage reminders]           │
│ └───────────────────────────┘ │                              │
└───────────────────────────────┴──────────────────────────────┘
```

(📎 marks rows with receipts. On phones the reminders panel stacks above the
table.)

Print history opens `/vehicles/{id}/history/print`, the buyer sheet for that
vehicle. It shows the VIN, year/make/model, service records oldest first (date,
odometer, vendor, and cost), the cost total from the history summary, and open
recalls. Hide costs reloads the page without prices. Printing hides the top
navigation and the controls, and the sheet fits Letter and A4.

### 3. Add / edit record (`/vehicles/{id}/records/new`)

```
┌──────────────────────────────────────────────┐
│ Add record - Dan's Outback                   │
├──────────────────────────────────────────────┤
│ Date          [2026-07-31]                   │
│ Service type  [Oil change            ▾][+new]│
│ Odometer (mi) [62,410      ]                 │
│ Cost          [$ 89.00     ]                 │
│ Vendor        [Jiffy Lube  ]                 │
│ Notes         [0W-20 full synthetic…       ] │
│ Receipts      [Choose files…] receipt.pdf ✕  │
│                                              │
│              [Cancel]  [Save record]         │
└──────────────────────────────────────────────┘
```

On mobile, "Choose files" opens the camera so a paper receipt can be photographed
directly into the form.

### 4. Record detail (`/records/{id}`)

```
┌──────────────────────────────────────────────┐
│ Oil change - Jun 12, 2026     [Edit] [Delete]│
├──────────────────────────────────────────────┤
│ Vehicle   Dan's Outback                      │
│ Odometer  62,410 mi        Cost  $89.00      │
│ Vendor    Jiffy Lube       By    Daniel      │
│ Notes     0W-20 full synthetic, filter #7317 │
│                                              │
│ Receipts                                     │
│ ┌────────┐ ┌────────┐                        │
│ │ [thumb]│ │  PDF   │   [+ Add receipt]      │
│ │ IMG_02 │ │invoice │                        │
│ └────────┘ └────────┘                        │
└──────────────────────────────────────────────┘
```

### 5. Reminders settings (`/vehicles/{id}/reminders`)

```
┌──────────────────────────────────────────────────────┐
│ Reminders - Dan's Outback              [+ Add]       │
├──────────────────────────────────────────────────────┤
│ Service type   Every (months)  Every (miles)  On/Off │
│ Oil change     [ 6 ]           [ 5000 ]        [on ] │
│ Tire rotation  [   ]           [ 7500 ]        [on ] │
│ Cabin filter   [12 ]           [     ]         [on ] │
│ Coolant        [36 ]           [30000]         [off] │
│                                                      │
│ Due when either the time or mileage interval is      │
│ reached, measured from the last matching record.     │
└──────────────────────────────────────────────────────┘
```

(Recipients come from the normalized Carma user list; reminders do not have a
per-row recipient field.)

### 6. Login (`/login`)

```
┌──────────────────────────────┐
│                              │
│           CARMA              │
│   Track every mile of        │
│   maintenance.               │
│                              │
│   [ G  Sign in with Google ] │
└──────────────────────────────┘
```

## HTMX interaction notes

- Records search/filter/sort: inputs trigger `hx-get` on the table body partial
  with a small debounce; URL query params kept in sync (`hx-push-url`) so filtered
  views are shareable and drive the CSV export.
- Reminder toggles and interval edits: inline `hx-post` per row, no full page
  reload.
- Receipt upload: standard multipart form post (progress via browser); thumbnails
  lazy-loaded.
- Delete actions use `hx-confirm` dialogs.

## Visual direction

- Same family as dined: white cards on a light neutral background, one accent color
  (a garage-y amber/orange), system font stack, generous touch targets.
- Status colors: red = overdue, amber = due soon, green/neutral = ok.
- Mobile-first layouts; the records table collapses to stacked cards under ~640px.
