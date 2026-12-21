-- PostgreSQL counterpart of ../058_product_delivery_review_rework.sql
-- (upstream 044): a failed independent review of the generic product LOOP
-- sends design.md back to 方案设计 (rework budget 2) instead of failing the
-- run. scripts/install-schema-extensions.sh replays it on install and
-- ./start.sh pull. Only an untouched review node changes: no rework target, a
-- budget that is absent or 0 (the value the application writes when it
-- re-saves the template), and 方案设计 still feeding it directly. Repeatable.
UPDATE generic_templates
SET payload = jsonb_set(jsonb_set(payload, '{Workflow,nodes,2,rejectTo}', '"design"'), '{Workflow,nodes,2,maxReworks}', '2'),
    updated_at = now()
WHERE id = 'generic-product-delivery'
  AND payload #>> '{Workflow,nodes,2,id}' = 'review'
  AND payload #>> '{Workflow,nodes,2,agentId}' = 'generic-product-delivery-review'
  AND payload #> '{Workflow,nodes,2,rejectTo}' IS NULL
  AND COALESCE(payload #> '{Workflow,nodes,2,maxReworks}', '0'::jsonb) = '0'::jsonb
  AND payload -> 'Workflow' -> 'nodes' @> '[{"id": "design"}]'::jsonb
  AND payload -> 'Workflow' -> 'edges' @> '[{"source": "design", "target": "review"}]'::jsonb;
