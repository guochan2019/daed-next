import test from "node:test";
import assert from "node:assert/strict";
import { defaultSubscriptionTag, subscriptionTagError } from "../web/js/presets.js";

test("reserve pending deletions and draft additions", () => {
  assert.equal(defaultSubscriptionTag([]), "sub_main");
  assert.equal(defaultSubscriptionTag([{tag:"sub_2"}], [{tag:"sub_main"}]), "sub_3");
});

test("subscription validation identifies the conflicting owner", () => {
  const subs = [{id:"a", tag:"sub_main", name:"主力"}];
  assert.equal(subscriptionTagError("sub_main", "a", subs), "");
  assert.equal(subscriptionTagError("bad-tag", "a", subs), "订阅标识仅支持英文、数字与下划线");
  assert.equal(subscriptionTagError("sub_main", "", subs), "订阅标识「sub_main」已被「主力」占用，请修改内部标识 Tag");
});
