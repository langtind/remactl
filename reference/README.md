# Reference

The API behind the REMA 1000 app Æ (iOS app 5.0.6, build 1320), as it was observed. The client in `internal/rema` is written from this directory and never from a guess.

## Verified

Observed 2026-11-28 by capturing the iOS app's traffic, and confirmed the same night with direct requests.

### Login (Auth0 at auth.id.reitanhub.no)

- The app logs in with authorization code and PKCE (S256) against `https://auth.id.reitanhub.no/authorize`, with the public client `yh5JSburNiTWpprqNwrv4Qr28dUHEdXv`, `redirect_uri=https://auth.id.reitanhub.no/ios/no.rema.bella/callback`, `audience=https://id-prod.reitanhub.no`, `scope=openid offline_access`, and a `nonce`. With the Vipps button it also sends `connection`; without it, the user goes through `/u/login/identifier` (phone number), `/u/login/passwordless-sms-challenge` (SMS code), and a `/u/custom-prompt/...` form that asks for a code sent by email.
- Vipps pins its certificates, so its part of the login cannot be captured, and it hands back to the app, not to a browser.
- `POST /oauth/token` with JSON `{grant_type: authorization_code, client_id, code, code_verifier, redirect_uri}` answers `access_token, expires_in: 5400, id_token, refresh_token, scope, token_type`. No client secret.
- The access token is a JWT that lasts 90 minutes.
- After the login the app calls `POST /rhub/ciam/signup` on the API host. remactl does not.

### Requests to api.rema.no

| Request | Answer |
| --- | --- |
| `GET /v1/bella/version` | `{service{maintenance, description}, versions{ios{minVersion}, android{minVersion}}, ...}`. Needs no token. Not used |
| `GET /v1/bella/customers/v2/minimal` | `{bonusBalance, bonusBalanceDecimal, mainMember}`. Not used |
| `GET /v1/bella/transaction/v2/heads` | `{bonusTotal, bonusTotalDecimal, purchaseTotal, discountTotal, transactions[], activateMazeButton}`. Each transaction: `purchaseDate` (ms since 1970), `storeId, storeName, amount, bonusPoints, bonusPointsDecimal, id` (a number of 13 digits), `transactionPayments[{meansOfPaymentDesc, amount}], verified, receiptNbr, scanAndPay` |
| `GET /v1/bella/transaction/v2/rows/<id>` | `{bonusPointsTotal, bonusPointsTotalDecimal, bonusPointsBasedOnReceipt, rows[], transactionPayments[]}`. Each row: `productCode, productDescription, prodtxt1, prodtxt2, prodtxt3, productGroupCode, productGroupDescription, bonusBased, pieces, amount, amountWithoutDeposit, discount, volume, unit, deposit, unitPrice, bonusPoints, bonusPointsDecimal` |
| `rows/1`, `rows/abc` | 400 with an empty body |
| any, with the key and no token | 401 `{statusCode: 401, message: "Not authorized"}` |
| any, with a token and no key | 401 "Access denied due to missing subscription key" |

- Only `Authorization` and `Ocp-Apim-Subscription-Key` are needed. The app also sends `X-App: Bella`, `X-App-Version`, `X-Platform: iOS`, `X-Device-ID`, `X-Mobile-NR` (the phone number), `X-Correlation-ID` and two load balancer cookies (`ASLBSA`, `ASLBSACORS`). The cookies and the user agent are not needed.
- `heads` gives the whole history with no paging; query parameters such as `limit`, `pageSize`, `fromDate` are ignored. It is not in time order. `purchaseTotal` is the sum of every purchase, so it is a total for the whole history, and `discountTotal` likewise.
- A row's `amount` is what was paid for it, after its `discount` and with its `deposit`; `discount` is negative. The amounts add up to the purchase's `amount` on all 4 receipts checked.
- `prodtxt3` is the EAN, and is missing on some rows. A group without a name has its code in `productGroupDescription`. A row sold by weight has `unit: "Kg"`, the weight in `volume` and the price per kilo in `unitPrice`; otherwise `unit` is `EA`.
- The history of the account checked went back to May 2024.

## Reported by others

Nothing.

## Unverified

- Renewal with `grant_type: refresh_token`. It was not tried, because the only refresh token came from the app's own login, and a rotation would have ended the app's session. Whether REMA rotates refresh tokens, and how long one lasts, is unknown.
- Whether `heads` is cut off for an account with many purchases. The account checked had 4.
- Whether the subscription key changes with new versions of the app.
