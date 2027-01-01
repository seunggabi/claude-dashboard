# Prepares a throwaway environment for recording demo/handoff.gif.
# Sourced by handoff.tape from the repository root; not meant to be run directly.
#
# It turns handoff on in a new repository below its temporary HOME. Only the user may do
# that, so this works in a terminal or on GitHub, but not when an agent runs it.

. demo/env.sh && demo_columns 124 || return 1

shop="$HOME/code/shop"
mkdir -p "$shop/cart" "$shop/checkout" "$HOME/code/docs"
printf 'package cart\n\n// Cart is what a customer wants to buy.\ntype Cart struct {\n\tItems []Item\n}\n' > "$shop/cart/cart.go"
printf 'package cart\n\n// Total is the price of all items.\nfunc (c Cart) Total() int { return sum(c.Items) }\n' > "$shop/cart/total.go"
printf 'package checkout\n' > "$shop/checkout/checkout.go"
demo_repo "$shop" main
demo_repo "$HOME/code/docs" main

for name in codex claude; do
  mkdir -p "$HOME/seat/$name"
  mkfifo "$HOME/seat/$name/in" "$HOME/seat/$name/out"
done
tmux new-session -d -s cd-design -c "$shop" "codex seat"
tmux new-session -d -s cd-docs -c "$HOME/code/docs" "claude idle"
tmux new-session -d -s cd-impl -c "$shop" "claude seat"

PS1='$ '
export AGENT9S_NO_SETUP=1
if (cd "$shop" && bash "$OLDPWD/demo/handoff-records.sh") > demo/shots/handoff-setup.log 2>&1; then
  cd "$HOME/code"
  echo "demo ready"
else
  tail -n 20 demo/shots/handoff-setup.log
fi
