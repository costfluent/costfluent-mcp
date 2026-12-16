# Environment virtual tag

## Outcome

One `environment` value on every cost (production, staging, development), derived from the provider tags however they are spelled and, where a cost carries no such tag, from its account, previewed with the cost each value would carry and saved as a virtual tag after a yes.

## Tools

1. `list_virtual_tags`, to see whether an environment tag exists; when one does, `environment-costs` reads it, and a change to it goes through `update_virtual_tag` instead.
2. `list_tag_keys` and `query_costs` grouped by `Tag:env` or `Tag:environment` and by `SubAccount`, for the keys, spellings and accounts there are.
3. `preview_virtual_tag` with key environment, the provider tag keys read first in order, a value map reading prod and production as one value, rules by account for the untagged rest, and a default value, for the cost each value would carry and what each rule matched.
4. `create_virtual_tag` with exactly the previewed definition, after the yes.

## Confirm before

`create_virtual_tag` or `update_virtual_tag`: show the preview's values and the cost under the empty value, then the key, tag keys, value map, rules and default, and ask. Save nothing without a yes.

## Leaves behind

One virtual tag reports can group and filter by, or nothing when the user says no. It moves no cost between owners; `set-up-allocation` does that.

`preview_virtual_tag` and the writes need **Manage tags**, which the Read only preset leaves out.

Docs: https://docs.costfluent.com/allocation/virtual-tags
