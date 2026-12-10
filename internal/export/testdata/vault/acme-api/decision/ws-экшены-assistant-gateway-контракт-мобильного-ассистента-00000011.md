---
id: 01a152b4-0000-7000-8000-000000000011
title: WS-экшены assistant-gateway — контракт мобильного ассистента
kind: decision
status: active
project: acme-api
component: src/assistant-gateway
summary: Менять только вместе с Flutter-приложением.
attrs:
  alternatives:
    - option: GraphQL
      why_not: дорого
  context: Мобильный ассистент
  decided_at: "2026-09-30"
  decision: Контракт
created_by: user
version: 3
created_at: "2026-10-01T15:30:00Z"
updated_at: "2026-10-02T02:30:00Z"
lore_export: true
---

# WS-экшены assistant-gateway — контракт мобильного ассистента

Менять только вместе с Flutter-приложением.

## Почему

Клиент парсит экшены строго.

## Links

- affects [[acme-mobile/acme-mobile|acme-mobile]]
- belongs_to [[acme-api/component/src-assistant-gateway-00000003|assistant-gateway]]
- implements [[acme-api/ticket/acme-306-00000013|ACME-306]]
