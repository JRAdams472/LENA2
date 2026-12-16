import { Fragment } from "react";
import type { Metadata } from "next";
import {
  DocPage,
  Callout,
  DocLink,
  DocList,
  P,
  Section,
  Screenshot,
} from "@/app/components/marketing/DocScaffold";

export const metadata: Metadata = {
  title: "Meal Planning — LENA docs",
};

export default function Page() {
  return (
    <DocPage title={"Meal Planning"} intro={"Meal planning in LENA is organized around weekly plans: one page per week, with a grid of days and meals."}>
        <Screenshot src={"/images/meal-plans.png"} alt={"Your meal plans"} device="web" />
      <Section title={"Creating a weekly plan"}>
        <DocList ordered items={[
          <Fragment key={0}>{"Go to "}<strong key={0}>{"Meal Planning → Weekly Plan"}</strong>{"."}</Fragment>,
          <Fragment key={1}>{"Create a new plan and pick its "}<strong key={0}>{"week start date"}</strong>{"."}</Fragment>,
          <Fragment key={2}>{"Open the plan — you'll see a card for each day of the week."}</Fragment>,
        ]} />
        <Screenshot src={"/images/meal-plan-week.png"} alt={"The weekly grid — dinners planned for Sunday and Monday"} device="web" />
      </Section>
      <Section title={"Filling in meals"}>
        <P>{<Fragment key={3}>{"Each day has slots for "}<strong key={0}>{"Breakfast, Lunch, and Dinner"}</strong>{". For each slot you can:"}</Fragment>}</P>
        <DocList items={[
          <Fragment key={4}>{"Pick a "}<strong key={0}>{"recipe"}</strong>{" from your household collection, or leave it blank"}</Fragment>,
          <Fragment key={5}>{"Set "}<strong key={0}>{"servings"}</strong>{" — how many people the meal needs to feed. Servings matter: they're used to scale ingredient quantities on your grocery list"}</Fragment>,
        ]} />
        <P>{<Fragment key={6}>{"Slot edits apply "}<strong key={0}>{"in place"}</strong>{" — changing the recipe or servings updates the slot rather than rebuilding it, so manually adjusted items on the slot survive the save."}</Fragment>}</P>
        <P>{<Fragment key={7}>{"You don't have to fill every slot — plan just dinners, or the whole week, whatever suits you."}</Fragment>}</P>
        <Callout>{<Fragment key={8}>{"If a planned recipe conflicts with someone's "}<DocLink key={0} href="/docs/allergy-tracking">{"allergy records"}</DocLink>{", the slot shows a warning chip — hover or tap for which member and which allergen."}</Fragment>}</Callout>
      </Section>
      <Section title={"The plan and the Dashboard"}>
        <P>{<Fragment key={9}>{"When today's date falls inside a plan's week, that plan becomes \"active\" and its meals show up on your "}<DocLink key={0} href="/docs/dashboard">{"Dashboard"}</DocLink>{" under today's Breakfast / Lunch / Dinner."}</Fragment>}</P>
      </Section>
      <Section title={"Nutrition at a glance"}>
        <P>{<Fragment key={10}>{"Every filled slot carries a small "}<strong key={0}>{"flame button"}</strong>{", and each day header carries one too. They open nutrition popups built on the same nutrition-label panel you see on recipe cards and items:"}</Fragment>}</P>
        <DocList items={[
          <Fragment key={11}><strong key={0}>{"Per meal"}</strong>{" — totals for that one slot's recipe, scaled to the slot's servings."}</Fragment>,
          <Fragment key={12}><strong key={0}>{"Per day"}</strong>{" — everything planned that day rolled together."}</Fragment>,
        ]} />
        <Screenshot src={"/images/meal-plan-meal-nutrition.png"} alt={"A meal's nutrition popup"} device="web" />
        <P>{<Fragment key={13}>{"Nutrition is honest about coverage: when some ingredients in a recipe have no nutrient data, the panel says so with a partial-coverage banner rather than presenting the totals as exact. Staples resolve through their ingredient's USDA nutrient panel first, so coverage is usually good for whole-food cooking."}</Fragment>}</P>
        <Screenshot src={"/images/meal-plan-day-nutrition.png"} alt={"A full day's nutrition popup"} device="web" />
      </Section>
      <Section title={"Generating a grocery list"}>
        <P>{<Fragment key={14}>{"From the plan page, hit "}<strong key={0}>{"Create Grocery List"}</strong>{". LENA walks the week's recipes and writes a grocery list with every ingredient across all planned recipes — "}<strong key={1}>{"scaled by each slot's servings, minus what your pantry already has"}</strong>{" (needs your stock fully covers are dropped). Run it again after adjusting the plan and it "}<strong key={2}>{"refreshes the same list in place"}</strong>{" — generated lines are recomputed, anything you added by hand survives, and you never end up with two lists for the same week."}</Fragment>}</P>
        <P>{<Fragment key={15}>{"See "}<DocLink key={0} href="/docs/grocery-lists">{"Grocery Lists"}</DocLink>{" for how to shop with it."}</Fragment>}</P>
      </Section>
      <Section title={"Printing the week"}>
        <P>{<Fragment key={16}>{"The plan page has a "}<strong key={0}>{"Print"}</strong>{" button in the week toolbar. It produces a one-page-per-week fridge-door sheet: the day/meal grid in flat black and white and blank cells left open for handwritten notes — no navigation, banners, or buttons. Print it and stick it on the fridge so the household can see the week without opening the app."}</Fragment>}</P>
      </Section>
      <Section title={"Copying last week"}>
        <P>{<Fragment key={17}><strong key={0}>{"Copy last week"}</strong>{" in the week toolbar fills the current plan from the plan exactly one week earlier. If the current week is still empty the copy just runs; when you have meals already planned, LENA asks first — copying "}<strong key={1}>{"replaces"}</strong>{" every existing slot, and the confirmation dialog names exactly how many entries would be replaced. Nothing is ever silently overwritten. Copying needs a plan to exist for the previous week with at least one meal in it; otherwise the toolbar shows a notice explaining why there is nothing to copy."}</Fragment>}</P>
      </Section>
      <Section title={"Editing and managing plans"}>
        <P>{<Fragment key={18}>{"From the meal plans list, each row offers "}<strong key={0}>{"Details"}</strong>{" (open the week grid) and "}<strong key={1}>{"Manage"}</strong>{" (rename, adjust the week, or delete). Destructive actions always ask first through a confirmation dialog."}</Fragment>}</P>
      </Section>
      <Section title={"Sharing"}>
        <P>{<Fragment key={19}>{"Weekly plans are household-shared: anyone in your household can open the plan and adjust it. Changes notify the other members, so nobody plans dinner on stale information."}</Fragment>}</P>
      </Section>
    </DocPage>
  );
}
