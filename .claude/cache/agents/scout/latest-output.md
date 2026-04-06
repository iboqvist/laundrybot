# Aptus Laundry Booking API Reference
Generated: 2026-04-06

## Summary

The Aptus portal at `https://portal.example.com/AptusPortal/` is an ASP.NET MVC 5 application
(ASP.NET 4.0.30319, MVC 5.2, IIS 10.0). It uses server-rendered HTML pages with jQuery AJAX for
partial page updates. All booking operations are GET requests that trigger server-side state
changes and redirect on completion.

There is no REST/JSON API — the "API" is MVC action methods that return HTML partials (for AJAX
calls) or redirect responses (for booking actions).

---

## 1. Authentication Flow

### Step 1: GET the login page (obtain anti-forgery token)

```
GET https://portal.example.com/AptusPortal/Account/Login
```

Response: `200 OK`, `Content-Type: text/html`

The HTML contains a hidden `<input name="__RequestVerificationToken">` field with a one-time
token. Extract this before submitting the login form.

### Step 2: POST login credentials

```
POST https://portal.example.com/AptusPortal/Account/Login
Content-Type: application/x-www-form-urlencoded
Referer: https://portal.example.com/AptusPortal/Account/Login
```

Form body fields:

| Field | Value | Notes |
|-------|-------|-------|
| `DeviceType` | `PC` | Always `PC` for desktop |
| `DesktopSelected` | `true` | Always `true` |
| `__RequestVerificationToken` | `<token from GET>` | Anti-forgery token from login page HTML |
| `UserName` | `0000-0000-000` | Aptus tenant number (format: `XXXX-XXXX-XXX`) |
| `Password` | `0000-0000-000` | Same as username for Aptus (PIN/personnummer) |
| `PwEnc` | `<encoded>` | Password XOR-encoded with `PasswordSalt` (see below) |
| `PasswordSalt` | `511` | Integer salt used for PwEnc encoding |

**PwEnc encoding algorithm:**
```python
import urllib.parse
def encode_password(password: str, salt: int) -> str:
    encoded = ''.join(chr(ord(c) ^ salt) for c in password)
    return urllib.parse.quote(encoded, safe='')
# Example: encode_password("0000-0000-000", 511) 
# → "%C7%8C%C7%89%C7%8D%C7%8D%C7%92%C7%86%C7%86%C7%8F%C7%87%C7%92%C7%8F%C7%89%C7%8A"
```

The salt value (511) appears to be a fixed constant for Aptus, but it may vary per installation.
It is sent as a plain-text field in the same POST. The encoding is client-side obfuscation only.

**On success:** `302 Redirect` to `/AptusPortal/`

**Session management:** The server sets an ASP.NET Forms Authentication cookie (`.ASPXAUTH` or
similar session cookie). The HAR file had cookies stripped for privacy, but standard ASP.NET
Forms Auth behavior applies: the session cookie is HttpOnly, Secure, and must be sent with every
subsequent request. No explicit cookie headers are visible in the HAR — the browser handled them
automatically.

### Logout

```
GET https://portal.example.com/AptusPortal/Account/LogOff
```

Observed in navigation links in the HTML. Clears the session.

---

## 2. All API Endpoints

### Base URL
```
https://portal.example.com/AptusPortal/
```

All responses include:
```
Cache-Control: no-cache, no-store, must-revalidate
Pragma: no-cache
Expires: -1
```

---

### GET /Account/Login
- **Method:** GET
- **Purpose:** Render login form, obtain `__RequestVerificationToken`
- **Response:** `200 text/html` (8314 bytes)
- **Auth required:** No

---

### POST /Account/Login
- **Method:** POST
- **Purpose:** Authenticate user
- **Body:** `application/x-www-form-urlencoded` (see Authentication Flow above)
- **Response:** `302 Redirect` to `/AptusPortal/` on success
- **Auth required:** No
- **Notes:** Requires `__RequestVerificationToken` from prior GET

---

### GET /
- **Method:** GET  
- **Purpose:** Home page / dashboard
- **Response:** `200 text/html` (14396 bytes)
- **Auth required:** Yes (redirects to login if not authenticated)

---

### GET /CustomerBooking
- **Method:** GET
- **Purpose:** "My bookings" page — shows active bookings and history
- **Response:** `200 text/html` (~27000-30000 bytes, varies with booking count)
- **Auth required:** Yes
- **Notes:** Contains booking cards with unbook buttons and JavaScript calling `ConfirmCancelBooking()`.
  Also contains "Ny bokning" (New booking) button that triggers category/location selection flow.

**Response HTML structure** (relevant sections):
```html
<!-- Active bookings -->
<div class="bookingCard">
    <div>22:00-00:00</div>          <!-- time slot -->
    <div class="cardSmallFont">MÅN 6 APR</div>  <!-- date -->
    <div>Grupp 3</div>               <!-- booking group name -->
    <div class="cardSmallFont">Idun Tvättstuga 2</div>  <!-- location name -->
    <button class="unbookButton" id="2353336">Avboka</button>
    <!-- The button ID is the bookingId used for Unbook -->
</div>

<!-- Historical bookings have data-disabled="disabled" and no unbook button -->
```

---

### GET /CustomerBooking/JsonGetSingleCustomerCategoryId
- **Method:** GET
- **Purpose:** Returns the user's single category ID (JSON), or "Multi" if they have access to multiple categories
- **Query params:** `_=<timestamp>` (cache-busting)
- **Request headers:** `X-Requested-With: XMLHttpRequest`, `Accept: application/json, text/javascript, */*; q=0.01`
- **Response:** `200 application/json` (33 bytes)
- **Auth required:** Yes (returns 302 if session expired)

**Response JSON format:**
```json
{ "status": "OK", "Payload": 35 }
// or if multiple categories:
{ "status": "OK", "Payload": "Multi" }
```

When `Payload` is a number → use it directly as `categoryId`.
When `Payload == "Multi"` → load `CustomerCategories` dialog for user selection.

---

### GET /CustomerBooking/JsonGetSingleCustomerLocationGroupId
- **Method:** GET
- **Purpose:** Returns the single bookingGroupId for a given category, or "Multi" if multiple groups exist
- **Query params:** `categoryId=<id>`, `_=<timestamp>`
- **Request headers:** `X-Requested-With: XMLHttpRequest`, `Accept: application/json`
- **Response:** `200 application/json` (33 bytes)
- **Auth required:** Yes

**Response JSON format:**
```json
{ "status": "OK", "Payload": 181 }
// or:
{ "status": "OK", "Payload": "Multi" }
```

When `Payload` is a number → navigate directly to `BookingCalendarOverview?bookingGroupId=<id>`.
When `Payload == "Multi"` → load `CustomerLocationGroups` dialog.

---

### GET /CustomerBooking/CustomerCategories
- **Method:** GET
- **Purpose:** Returns HTML partial for category selection dialog
- **Request headers:** `X-Requested-With: XMLHttpRequest`, `Accept: text/html, */*; q=0.01`
- **Response:** `200 text/html` (655 bytes)
- **Auth required:** Yes
- **Notes:** Loaded via jQuery AJAX into `#dialog-categories`. Contains links/buttons to select a category.

---

### GET /CustomerBooking/CustomerLocationGroups
- **Method:** GET
- **Purpose:** Returns HTML partial for location/booking-group selection dialog
- **Query params:** `categoryId=<id>`, optionally `passDate=<YYYY-MM-DD>`
- **Request headers:** `X-Requested-With: XMLHttpRequest`, `Accept: text/html, */*; q=0.01`
- **Response:** `200 text/html` (4776–5335 bytes depending on passDate)
- **Auth required:** Yes
- **Notes:** 
  - Without `passDate`: shows all groups (5335 bytes for categoryId=35)
  - With `passDate`: shows groups with availability context for that date (4776 bytes)
  - Loaded via jQuery AJAX into `#dialog-locationsGroups`

---

### GET /CustomerBooking/BookingCalendarOverview
- **Method:** GET
- **Purpose:** Shows weekly calendar overview for a booking group — one week, all time slots, book/available status
- **Query params:** 
  - `bookingGroupId=<id>` (required)
  - `overviewOffsetMonday=<YYYY-MM-DD>` (optional — which week's Monday to show; defaults to current week)
- **Response:** `200 text/html` (~50000 bytes)
- **Auth required:** Yes
- **Notes:** Full page (not AJAX partial). Contains a grid of days × time slots. Clicking a slot navigates to `BookingCalendar` for that day. Has "First available" shortcut. Also loads `CustomerLocationGroups` as a dialog for switching groups.

---

### GET /CustomerBooking/BookingCalendar
- **Method:** GET
- **Purpose:** Shows detailed day view for a specific date — all time slots (passNo 0, 1, 2...) with book/unbook buttons
- **Query params:**
  - `bookingGroupId=<id>` (required)
  - `passDate=<YYYY-MM-DD>` (required)
- **Response:** `200 text/html` (~71000 bytes)
- **Auth required:** Yes
- **Notes:** Full page. Contains individual time slot entries. Each bookable slot shows a "Boka" link/button with URL `Book?passNo=<N>&passDate=<date>&bookingGroupId=<id>`. Already-booked slots (by you) show an "Avboka" button. Slots booked by others show as unavailable.

---

### GET /CustomerBooking/Book
- **Method:** GET
- **Purpose:** Book a specific time slot
- **Query params:**
  - `passNo=<int>` (time slot index within the day, starting at 0)
  - `passDate=<YYYY-MM-DD>` (date of the booking)
  - `bookingGroupId=<int>` (which laundry room group)
- **Response:** `302 Redirect` to `BookingCalendar?bookingGroupId=<id>&passDate=<date>`
- **Auth required:** Yes
- **Notes:** 
  - Idempotent in effect — booking succeeds server-side before the redirect
  - After redirect, the BookingCalendar for the same date reloads showing the booking
  - `passNo=0` = first time slot of day, `passNo=1` = second slot, etc.
  - The new booking's ID (for later cancellation) will appear in the rendered page

---

### GET /CustomerBooking/FirstAvailable
- **Method:** GET
- **Purpose:** Shows the first N available time slots across all groups for a category
- **Query params:**
  - `categoryId=<id>` (required)
  - `firstX=<int>` (number of results to show, e.g. `10`)
- **Response:** `200 text/html` (19402 bytes)
- **Auth required:** Yes
- **Notes:** Full page showing a list of available slots. Each entry has a "Book" link pointing to `BookFirstAvailable`.

---

### GET /CustomerBooking/BookFirstAvailable
- **Method:** GET
- **Purpose:** Book the first available slot directly from the FirstAvailable list
- **Query params:**
  - `passNo=<int>` (slot index)
  - `passDate=<YYYY-MM-DD>` (date)
  - `bookingGroupId=<int>` (group)
- **Response:** `302 Redirect` to `/AptusPortal/CustomerBooking`
- **Auth required:** Yes
- **Notes:** Unlike `Book` (which redirects to calendar), this redirects back to the "My bookings" page.

---

### GET /CustomerBooking/Unbook/{bookingId}
- **Method:** GET
- **Purpose:** Cancel an existing booking
- **Path param:** `bookingId` — the integer booking ID (e.g. `2360028`)
- **Response:** `302 Redirect` to `/AptusPortal/CustomerBooking`
- **Auth required:** Yes
- **Notes:** 
  - `bookingId` comes from the `id` attribute of the `.unbookButton` element in the `CustomerBooking` HTML
  - The browser triggers a confirmation dialog (`ConfirmCancelBooking`) before navigating here
  - After redirect, `CustomerBooking` shows a feedback dialog: "Ditt pass har blivit avbokat." (Your slot has been cancelled)

---

## 3. Booking Flow

### Flow A: New Booking via Calendar

```
1. GET /CustomerBooking
   → Page loads; click "Ny bokning"

2. AJAX GET /CustomerBooking/JsonGetSingleCustomerCategoryId
   → Returns { Payload: 35 }  (single category, skip dialog)

3. AJAX GET /CustomerBooking/JsonGetSingleCustomerLocationGroupId?categoryId=35
   → Returns { Payload: "Multi" }  (multiple groups, show dialog)

4. AJAX GET /CustomerBooking/CustomerLocationGroups?categoryId=35
   → HTML partial with group selection buttons

5. User picks group → navigate to:
   GET /CustomerBooking/BookingCalendarOverview?bookingGroupId=183
   → Week overview page

6. User clicks a day → navigate to:
   GET /CustomerBooking/BookingCalendar?bookingGroupId=183&passDate=2026-04-08
   → Day detail page with individual slots

7. User clicks "Boka" on a slot:
   GET /CustomerBooking/Book?passNo=0&passDate=2026-04-08&bookingGroupId=183
   → 302 Redirect to BookingCalendar (same date)

8. BookingCalendar reloads showing the booking confirmed
```

### Flow B: First Available

```
1. GET /CustomerBooking
   → Click "Första lediga" (First available) button

2. GET /CustomerBooking/FirstAvailable?categoryId=35&firstX=10
   → Page showing 10 upcoming available slots

3. User clicks "Boka" on desired slot:
   GET /CustomerBooking/BookFirstAvailable?passNo=0&passDate=2026-04-07&bookingGroupId=181
   → 302 Redirect to /CustomerBooking

4. CustomerBooking reloads with new booking visible
```

### Flow C: Cancel Booking

```
1. GET /CustomerBooking
   → Shows active bookings with "Avboka" buttons

2. User clicks "Avboka" on a booking:
   → JS confirmation dialog fires (ConfirmCancelBooking)
   → On confirm: GET /CustomerBooking/Unbook/2360028
   → 302 Redirect to /CustomerBooking

3. CustomerBooking reloads with message "Ditt pass har blivit avbokat."
```

---

## 4. Session Management

### Mechanism
Standard ASP.NET Forms Authentication. The session cookie is managed automatically by the browser.
The HAR does not reveal cookie names (stripped for privacy), but the app behaves as a standard
ASP.NET Forms Auth application where:
- Session is established on successful login POST
- Session persists via HTTP cookie across requests
- If session expires, any authenticated endpoint returns `302` to `/Account/Login`

### CSRF Protection
The `__RequestVerificationToken` is used **only on the login POST**. No CSRF tokens are required
for any booking operations (all use GET requests, which is architecturally unusual but confirmed
by the HAR — Book, Unbook, BookFirstAvailable are all GET).

### Anti-Cache Headers
The server sends `Cache-Control: no-cache, no-store, must-revalidate` on all responses.
AJAX requests append a `_=<unix-timestamp-ms>` cache-busting parameter (jQuery default).

### Required Headers for AJAX Calls
```
X-Requested-With: XMLHttpRequest
Accept: application/json, text/javascript, */*; q=0.01   (for JSON endpoints)
Accept: text/html, */*; q=0.01                          (for HTML partial endpoints)
```

---

## 5. Key IDs

### categoryId
- **What it is:** Identifies the booking *category* (type of resource, e.g. "Laundry").
- **Observed value:** `35` (the only category for this user/building)
- **How to get it:** `JsonGetSingleCustomerCategoryId` (returns the ID if single, `"Multi"` if several)

### bookingGroupId
- **What it is:** Identifies a specific *booking group* (a laundry room or set of machines at a location).
- **Observed values:**
  - `180` — one laundry group (browsed but not booked)
  - `181` — another laundry group (used for FirstAvailable booking)
  - `183` — another laundry group (used for manual calendar booking)
- **How to get it:** `JsonGetSingleCustomerLocationGroupId?categoryId=<id>` (returns the ID if single, `"Multi"` if several)
- **Used in:** `BookingCalendarOverview`, `BookingCalendar`, `Book`, `BookFirstAvailable`

### passNo
- **What it is:** Zero-based index of the time slot within a given date for a booking group.
- **Values:** `0`, `1`, `2`, ... (number of available passes per day varies by group)
- **Observed:** `passNo=0` and `passNo=1` both used on `2026-04-08` for `bookingGroupId=183`
- **How to get it:** Rendered in the `BookingCalendar` page as part of "Boka" button URLs

### bookingId (Unbook path parameter)
- **What it is:** Server-assigned integer ID for a confirmed booking.
- **Observed values:** `2353336`, `2358814`, `2360028`, `2360031`, `2360032`
- **How to get it:** Appears as the `id` attribute of `.unbookButton` elements in `CustomerBooking` HTML.
  Also visible in `ConfirmCancelBooking(...)` JS call in the page.
- **Used in:** `Unbook/{bookingId}`

### passDate
- **What it is:** ISO date string `YYYY-MM-DD` for the booking date.
- **Format:** `2026-04-08` etc.

---

## 6. Architecture Map

```
Browser                              Server (ASP.NET MVC 5)
  │                                        │
  ├─ GET /Account/Login ────────────────── │ Returns HTML with __RequestVerificationToken
  ├─ POST /Account/Login ───────────────── │ Validates, sets session cookie
  │                                        │
  ├─ GET /CustomerBooking ──────────────── │ My bookings page (full HTML)
  │   └─ AJAX GET JsonGetSingleCustomer... │   → JSON: { status, Payload }
  │   └─ AJAX GET CustomerCategories ───── │   → HTML partial (dialog)
  │   └─ AJAX GET CustomerLocationGroups── │   → HTML partial (dialog)
  │                                        │
  ├─ GET /BookingCalendarOverview ───────── │ Week grid (full HTML)
  │   └─ AJAX GET CustomerLocationGroups── │   → HTML partial (location switcher)
  │                                        │
  ├─ GET /BookingCalendar ───────────────── │ Day detail (full HTML)
  │                                        │
  ├─ GET /Book?passNo=N&passDate=D&...──── │ → 302 to BookingCalendar
  │                                        │
  ├─ GET /FirstAvailable ────────────────── │ First N available slots (full HTML)
  ├─ GET /BookFirstAvailable ────────────── │ → 302 to CustomerBooking
  │                                        │
  └─ GET /Unbook/{bookingId} ────────────── │ → 302 to CustomerBooking
```

---

## 7. Practical Notes for Automation

### Python session example

```python
import requests
import urllib.parse
from bs4 import BeautifulSoup

BASE = "https://portal.example.com/AptusPortal"
USERNAME = "0000-0000-000"
PASSWORD = "0000-0000-000"  # same as username for Aptus
SALT = 511

def encode_password(password, salt):
    return urllib.parse.quote(''.join(chr(ord(c) ^ salt) for c in password), safe='')

session = requests.Session()
session.headers['User-Agent'] = 'Mozilla/5.0'

# 1. Get login page (grab anti-forgery token)
r = session.get(f"{BASE}/Account/Login")
soup = BeautifulSoup(r.text, 'html.parser')
token = soup.find('input', {'name': '__RequestVerificationToken'})['value']

# 2. Login
r = session.post(f"{BASE}/Account/Login", data={
    'DeviceType': 'PC',
    'DesktopSelected': 'true',
    '__RequestVerificationToken': token,
    'UserName': USERNAME,
    'Password': PASSWORD,
    'PwEnc': encode_password(PASSWORD, SALT),
    'PasswordSalt': str(SALT),
}, allow_redirects=True)
# Session cookie is now stored in `session`

# 3. Get my bookings
r = session.get(f"{BASE}/CustomerBooking")
# Parse bookingCard elements from r.text

# 4. Get category/group IDs
import time
r = session.get(f"{BASE}/CustomerBooking/JsonGetSingleCustomerCategoryId",
                params={'_': int(time.time()*1000)},
                headers={'X-Requested-With': 'XMLHttpRequest'})
category_id = r.json()['Payload']

r = session.get(f"{BASE}/CustomerBooking/JsonGetSingleCustomerLocationGroupId",
                params={'categoryId': category_id, '_': int(time.time()*1000)},
                headers={'X-Requested-With': 'XMLHttpRequest'})
group_id = r.json()['Payload']

# 5. Book a slot
r = session.get(f"{BASE}/CustomerBooking/Book", params={
    'passNo': 0,
    'passDate': '2026-04-10',
    'bookingGroupId': group_id,
}, allow_redirects=True)

# 6. Cancel a booking (need bookingId from CustomerBooking HTML)
r = session.get(f"{BASE}/CustomerBooking/Unbook/2360028", allow_redirects=True)
```

### Key constraints observed
- All booking mutations (Book, Unbook, BookFirstAvailable) use **GET**, not POST.
- No CSRF token is required for booking operations.
- The `passNo` for a given date can only be determined by scraping the `BookingCalendar` page.
- `bookingId` for cancellation can only be determined by scraping the `CustomerBooking` page.
- The `PasswordSalt` value of `511` was observed in this session; it may be static for Aptus or per-installation.

---

## 8. Full URL Reference Table

| Method | Path | Key Params | Returns | Purpose |
|--------|------|------------|---------|---------|
| GET | `/Account/Login` | — | HTML | Login form |
| POST | `/Account/Login` | form fields | 302 → `/` | Authenticate |
| GET | `/Account/LogOff` | — | redirect | Logout |
| GET | `/` | — | HTML | Home/dashboard |
| GET | `/CustomerBooking` | — | HTML | My bookings |
| GET | `/CustomerBooking/JsonGetSingleCustomerCategoryId` | `_` | JSON | Get category ID |
| GET | `/CustomerBooking/JsonGetSingleCustomerLocationGroupId` | `categoryId`, `_` | JSON | Get group ID |
| GET | `/CustomerBooking/CustomerCategories` | — | HTML | Category picker partial |
| GET | `/CustomerBooking/CustomerLocationGroups` | `categoryId`, `passDate?` | HTML | Group picker partial |
| GET | `/CustomerBooking/BookingCalendarOverview` | `bookingGroupId`, `overviewOffsetMonday?` | HTML | Week overview |
| GET | `/CustomerBooking/BookingCalendar` | `bookingGroupId`, `passDate` | HTML | Day slot view |
| GET | `/CustomerBooking/Book` | `passNo`, `passDate`, `bookingGroupId` | 302 → calendar | **Book a slot** |
| GET | `/CustomerBooking/BookFirstAvailable` | `passNo`, `passDate`, `bookingGroupId` | 302 → bookings | **Book first available** |
| GET | `/CustomerBooking/FirstAvailable` | `categoryId`, `firstX` | HTML | View first N available |
| GET | `/CustomerBooking/Unbook/{bookingId}` | path param | 302 → bookings | **Cancel a booking** |

