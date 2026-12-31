# Lets the two sessions of demo/setup-handoff.sh work on two tasks: one ends with a
# result that waits for its review, the other one with an open question.
set -euo pipefail

# Never in the HOME of the user: demo/env.sh sets both.
if [ -z "${DEMO_HOME:-}" ] || [ "$HOME" != "$DEMO_HOME" ]; then
  echo "run this with demo/setup-handoff.sh" >&2
  exit 1
fi

# user ARGS...: a handoff command of the user. It prints the data of the answer.
user() { claude-dashboard handoff --json "$@" | tee /dev/stderr | jq -e .data; }

# seat NAME ARGS...: the same in the session of codex or claude, with the text on stdin.
seat() {
  local seat="$HOME/seat/$1"
  shift
  cat > "$seat/stdin"
  { printf '%q ' claude-dashboard handoff --json "$@"; echo; } > "$seat/in"
  tee /dev/stderr < "$seat/out" | jq -e .data
  [ "$(cat "$seat/status")" = 0 ]
}

# start: codex writes the design on stdin, the user approves it and claude starts.
# It prints the ID of the task.
start() {
  local version task
  version="$(seat codex design save | jq -er .version.id)"
  user design approve "$version" > /dev/null
  task="$(seat codex design send "$version" < /dev/null | jq -er .task.id)"
  seat claude task accept "$task" < /dev/null > /dev/null
  echo "$task"
}

user enable > /dev/null
user link create cd-design cd-impl > /dev/null

date="$(start <<'END'
# Show the delivery date in the cart

## Goal

Customers see on which day their order arrives before they pay.

## Out of scope

- Delivery to other countries.

## Files to change

- `cart/cart.go`
- `cart/delivery.go`

## Done conditions

- The cart shows the delivery date of each item.
- An item that is sold out shows no date.

## Verification commands

```sh
go test ./cart
go vet ./cart
```
END
)"

printf 'package cart\n\n// Delivery is the day on which an item arrives.\nfunc (i Item) Delivery() string { return i.day }\n' > cart/delivery.go
printf '\n// Dates are the delivery dates of all items.\nfunc (c Cart) Dates() []string { return days(c.Items) }\n' >> cart/cart.go
printf '\n// Shipping is the price of the delivery.\nfunc (c Cart) Shipping() int { return 5 }\n' >> cart/total.go
sleep 2 # a test that ends in the second of the last change counts as older
now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

form="$(seat claude task template "$date" < /dev/null | jq -er .template)"
{
  printf '%s\n\n' "${form%%## Summary*}"
  cat <<END
## Summary

The cart shows the delivery date of each item. Shipping costs are now in the total.

## Tests

- \`go test ./cart\`: exit 0, $now
- \`go vet ./cart\`: not run

## Evidence

- c1: \`go test ./cart\` has a test for three items
- c2: the same test has an item that is sold out
END
} | seat claude task submit "$date" > /dev/null

codes="$(start <<'END'
# Accept discount codes at the checkout

## Goal

Customers can type a discount code and see the lower price at once.

## Out of scope

- A page to create codes.

## Files to change

- `checkout/`

## Done conditions

- A valid code lowers the price.
- An unknown code shows a message and keeps the price.

## Verification commands

```sh
go test ./checkout
```
END
)"
seat claude task ask "$codes" > /dev/null <<'END'
Can a customer use two codes for one order?

- One code only: a second code replaces the first one.
- Both codes: the discounts are added up.
END
