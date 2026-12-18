import { Fragment } from "react";
import type { Metadata } from "next";
import {
  DocPage,
  DocLink,
  DocList,
  DocTable,
  P,
  Section,
  Screenshot,
} from "@/app/components/marketing/DocScaffold";

export const metadata: Metadata = {
  title: "Ingredients — LENA docs",
};

export default function Page() {
  return (
    <DocPage title={"Ingredients"} intro={"LENA draws a line between the food and the product:"}>
        <DocList items={[
          <Fragment key={0}>{"An "}<strong key={0}>{"ingredient"}</strong>{" is the generic thing a recipe calls for — "}<em key={1}>{"garlic"}</em>{", "}<em key={2}>{"olive oil"}</em>{", "}<em key={3}>{"corn"}</em>{"."}</Fragment>,
          <Fragment key={1}>{"An "}<strong key={0}>{"item"}</strong>{" is a branded product you can actually buy — "}<em key={1}>{"Ahold Garlic Salt"}</em>{", "}<em key={2}>{"Green Giant Corn Niblets"}</em>{"."}</Fragment>,
        ]} />
        <P>{<Fragment key={2}>{"Recipes, meal plans, and grocery lists can reference either, so a recipe can say \"corn\" without committing you to a brand — and your pantry stays item-precise."}</Fragment>}</P>
      <Section title={"Recipes: ingredient first, brand optional"}>
        <P>{<Fragment key={3}>{"When you add a line to a recipe, the "}<strong key={0}>{"Ingredient"}</strong>{" picker comes first. Type a name to search the catalog of generic ingredients, or pick "}<strong key={1}>{"Create \"…\""}</strong>{" to mint a new one on the spot. The "}<strong key={2}>{"Preferred brand"}</strong>{" picker underneath is optional — use it when the recipe genuinely wants a specific product (\"Heinz ketchup\"), and the row still displays ingredient-first."}</Fragment>}</P>
        <Screenshot src={"/images/recipe-detail-ingredients.png"} alt={"The recipe editor — ingredient picker, optional preferred brand, and a mixed item table"} device="web" />
        <P>{<Fragment key={4}>{"A line can be:"}</Fragment>}</P>
        <DocTable head={["Form","Example","What it means"]} rows={[[<Fragment key={5}>{"Ingredient only"}</Fragment>, <Fragment key={6}><code key={0}>{"garlic"}</code></Fragment>, <Fragment key={7}>{"Any garlic product counts"}</Fragment>], [<Fragment key={8}>{"Ingredient + preferred brand"}</Fragment>, <Fragment key={9}><code key={0}>{"salt — Ahold Garlic Salt"}</code></Fragment>, <Fragment key={10}>{"Prefer this product, but it's still \"salt\""}</Fragment>], [<Fragment key={11}>{"Item only (classic)"}</Fragment>, <Fragment key={12}><code key={0}>{"Ahold Angel Hair Pasta"}</code></Fragment>, <Fragment key={13}>{"Exactly this product"}</Fragment>]]} />
        <P>{<Fragment key={14}>{"Existing branded recipe lines keep working unchanged — ingredients are additive, not a migration you have to do."}</Fragment>}</P>
      </Section>
      <Section title={"Usual brands"}>
        <P>{<Fragment key={15}>{"When a grocery line is ingredient-only, the first time you check it off LENA asks "}<strong key={0}>{"\"Which \\<ingredient\\> did you buy?\""}</strong>{" Pick the product you grabbed and two things happen: the line is checked and the pantry is credited with "}<em key={1}>{"that item"}</em>{", and LENA remembers it as your household's "}<strong key={2}>{"usual brand"}</strong>{" for that ingredient."}</Fragment>}</P>
        <Screenshot src={"/images/grocery-brand-picker.png"} alt={"The brand picker on first check-off"} device="web" />
        <P>{<Fragment key={16}>{"From then on, that ingredient's grocery lines show a \"usually buys …\" caption and check straight off against the remembered product — no picker. You can also tap "}<strong key={0}>{"Check off without a brand"}</strong>{" to credit the ingredient generically instead."}</Fragment>}</P>
        <Screenshot src={"/images/grocery-list.png"} alt={"A checked ingredient line showing its remembered usual brand"} device="web" />
      </Section>
      <Section title={"Household overrides"}>
        <P>{<Fragment key={17}>{"A catalog item can carry a "}<em key={0}>{"canonical"}</em>{" ingredient (admins set it under "}<strong key={1}>{"Inventory → Items → edit"}</strong>{" — the "}<strong key={2}>{"Catalog ingredient"}</strong>{" field). If your household buys a product that's categorized differently — or isn't categorized at all — the "}<strong key={3}>{"Household ingredient"}</strong>{" field on the same dialog lets "}<em key={4}>{"your"}</em>{" household map it to a different ingredient without touching the shared catalog. Your override wins everywhere your household looks; other households keep the catalog mapping."}</Fragment>}</P>
      </Section>
      <Section title={"Managing ingredients (admins)"}>
        <P>{<Fragment key={18}><strong key={0}>{"Inventory → Ingredients"}</strong>{" lists every ingredient with search, create, edit, deactivate, per-ingredient nutrient panel entry — and "}<strong key={1}>{"Merge into…"}</strong>{", which repoints every recipe line, grocery line, usual-brand memory, and household override from a duplicate into the canonical ingredient. Use it when \"carrot\" and \"carrots\" both got created."}</Fragment>}</P>
        <Screenshot src={"/images/ingredients-admin.png"} alt={"The ingredients admin page"} device="web" />
      </Section>
      <Section title={"USDA nutrition mapping"}>
        <P>{<Fragment key={19}>{"The ingredient catalog covers the canonical "}<strong key={0}>{"USDA FoodData Central"}</strong>{" foods (Foundation and SR Legacy datasets) — a one-time mint pass created an ingredient for every canonical food that lacked one, and the deterministic mapping engine attaches the rest. A mapped ingredient carries:"}</Fragment>}</P>
        <DocList items={[
          <Fragment key={20}>{"a "}<strong key={0}>{"nutrient panel"}</strong>{" — calories, macros, and micronutrients per 100 g, so recipe and meal-plan nutrition resolves real numbers for ingredient lines even before any brand is chosen"}</Fragment>,
          <Fragment key={21}>{"a "}<strong key={0}>{"portion table"}</strong>{" — the USDA's household measures for that food (\"large egg\" = 50 g, \"cup, shredded\" for cheese), which is how quantity text like \"2 large eggs\" resolves to grams"}</Fragment>,
          <Fragment key={22}><strong key={0}>{"generated aliases"}</strong>{" — alternate names like "}<code key={1}>{"large eggs"}</code>{", "}<code key={2}>{"unsalted butter"}</code>{", or "}<code key={3}>{"sharp cheddar cheese"}</code>{" that make typed and scanned input hit the right ingredient more often"}</Fragment>,
        ]} />
        <P>{<Fragment key={23}>{"Recipes and meal plans resolve nutrition ingredient-first and fall back to the preferred brand's panel when a line has one."}</Fragment>}</P>
      </Section>
      <Section title={"Nutrition when you create an ingredient"}>
        <P>{<Fragment key={24}>{"Typing a new ingredient into the recipe editor doesn't just mint a bare row — LENA runs "}<strong key={0}>{"canonical matching"}</strong>{" behind the scenes:"}</Fragment>}</P>
        <DocList items={[
          <Fragment key={25}><strong key={0}>{"Variant spellings fold."}</strong>{" \"Amaranth grains\" returns the canonical "}<em key={1}>{"amaranth grain"}</em>{" instead of minting a duplicate — the same canonicalization the USDA engine uses, so the catalog stays deduplicated as it grows."}</Fragment>,
          <Fragment key={26}><strong key={0}>{"USDA-backed foods self-nutrition."}</strong>{" If the new ingredient genuinely is new but matches canonical USDA rows (say you type a food the catalog simply hadn't needed yet), the nutrient panel, portion table, and aliases attach immediately — no popup, no extra work."}</Fragment>,
          <Fragment key={27}><strong key={0}>{"Anything still nutrientless opens a guided popup."}</strong>{" LENA searches your product catalog for matching branded items and offers to copy one product's nutrition facts onto the ingredient — after which "}<em key={1}>{"every"}</em>{" recipe using the ingredient counts them, not just lines with that brand picked."}</Fragment>,
        ]} />
        <Screenshot src={"/images/ingredient-nutrition-popup.png"} alt={"The popup offering real branded products for a freshly created ingredient"} device="web" />
        <Screenshot src={"/images/ingredient-nutrition-popup-picked.png"} alt={"The confirmation after picking a product — the values now count everywhere"} device="web" />
        <DocList items={[
          <Fragment key={28}><strong key={0}>{"No matching product? Enter it manually."}</strong>{" When the search comes up empty — spice blends, homemade staples, anything without a branded twin — the popup offers a manual entry window: per-100 g nutrient rows straight off a package label or trusted reference."}</Fragment>,
        ]} />
        <Screenshot src={"/images/ingredient-nutrition-no-match.png"} alt={"The no-match state offering manual entry"} device="web" />
        <Screenshot src={"/images/ingredient-nutrition-manual.png"} alt={"The manual nutrient entry window — per-100 g rows with add and remove"} device="web" />
        <P>{<Fragment key={29}>{"Skipping is always fine and honest: the ingredient simply reports as unmeasured mass in nutrition totals until data arrives. The same entry window lives on the "}<strong key={0}>{"ingredients admin page"}</strong>{" for after-the-fact corrections."}</Fragment>}</P>
        <P>{<Fragment key={30}>{"Ingredients also carry "}<strong key={0}>{"allergen flags"}</strong>{" ("}<code key={1}>{"contains"}</code>{" / "}<code key={2}>{"may contain"}</code>{", set in the ingredient edit dialog) — flagging an ingredient protects every recipe that references it. See "}<DocLink key={3} href="/docs/allergy-tracking">{"Allergy Tracking"}</DocLink>{"."}</Fragment>}</P>
      </Section>
      <Section title={"Product-to-ingredient links"}>
        <P>{<Fragment key={31}>{"Catalog items link to ingredients automatically where the evidence is strong — a deterministic linker matches name structure, FDC category, and aliases, and only writes rows no human has ever decided (links carry provenance; curated and admin links are untouchable). Rows the linker can't decide with high confidence land in "}<strong key={0}>{"Inventory → Item link review"}</strong>{" (admin-only): accept the suggested ingredient, correct to any other ingredient, or dismiss. The queue is the curated path for genuinely ambiguous products — nothing is ever auto-guessed into place."}</Fragment>}</P>
        <P>{<Fragment key={32}>{"Enriched branded products also carry their "}<strong key={0}>{"ingredient statements"}</strong>{" from the USDA archive, and allergen evidence parsed from those statements flows into the allergen-suggestion review queue with clause-level rationale — see "}<DocLink key={1} href="/docs/allergy-tracking">{"Allergy Tracking"}</DocLink>{"."}</Fragment>}</P>
      </Section>
      <Section title={"Where ingredients show up"}>
        <DocList items={[
          <Fragment key={33}><strong key={0}>{"Grocery lists"}</strong>{" — ingredient-primary labels with \"usually buys …\" brand captions; the "}<DocLink key={1} href="/docs/grocery-lists">{"brand picker"}</DocLink>{" on first check-off"}</Fragment>,
          <Fragment key={34}><strong key={0}>{"Allergy warnings"}</strong>{" — ingredient flags roll up into recipe, meal-plan, and grocery warnings ("}<DocLink key={1} href="/docs/allergy-tracking">{"Allergy Tracking"}</DocLink>{")"}</Fragment>,
          <Fragment key={35}><strong key={0}>{"Meal plans & events"}</strong>{" — recipe lines display the ingredient name with the preferred brand after a dash"}</Fragment>,
          <Fragment key={36}><strong key={0}>{"Household tweaks"}</strong>{" — a "}<DocLink key={1} href="/docs/recipes#household-tweaks">{"tweak"}</DocLink>{" can swap a line to a different ingredient or add an ingredient-keyed line without touching the shared recipe"}</Fragment>,
          <Fragment key={37}><strong key={0}>{"Barcode scanning"}</strong>{" — a scanned item shows its resolved ingredient, and unlinked items offer to map one"}</Fragment>,
          <Fragment key={38}><strong key={0}>{"Mobile"}</strong>{" — the same pickers and flows as the web ("}<DocLink key={1} href="/docs/mobile-grocery">{"Grocery Lists"}</DocLink>{", "}<DocLink key={2} href="/docs/mobile-recipes">{"Recipes"}</DocLink>{")"}</Fragment>,
        ]} />
      </Section>
    </DocPage>
  );
}
