-- +goose Up
-- A space's notice is now a code the console translates (knowledge/space_error.go). The two that
-- the indexer compares by value are rewritten; other old notices stay as text and clear by
-- themselves once the service answers.
UPDATE knowledge_embedding_spaces SET last_error = 'batch_cleanup_pending'
 WHERE last_error = '批量地址返回的向量与主地址不一致，已停用批量地址；还有向量待清除，稍后自动继续';
UPDATE knowledge_embedding_spaces SET last_error = 'batch_fallback'
 WHERE last_error = '批量地址不可用，已改用主地址';

-- +goose Down
UPDATE knowledge_embedding_spaces SET last_error = '批量地址返回的向量与主地址不一致，已停用批量地址；还有向量待清除，稍后自动继续'
 WHERE last_error = 'batch_cleanup_pending';
UPDATE knowledge_embedding_spaces SET last_error = '批量地址不可用，已改用主地址'
 WHERE last_error = 'batch_fallback';
