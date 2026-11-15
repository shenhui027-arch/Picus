-- +goose Up
ALTER TABLE assistant_messages
    ADD COLUMN notice_code TEXT NOT NULL DEFAULT '',
    ADD COLUMN error_code TEXT NOT NULL DEFAULT '',
    ADD COLUMN error_params JSONB;

UPDATE assistant_messages AS m
SET error_code = codes.code
FROM (VALUES
    ('服务器内部错误', 'internal'),
    ('回复已生成，但保存失败', 'save_failed'),
    ('模型没有给出回答', 'no_answer')
) AS codes(message, code)
WHERE m.error = codes.message;

UPDATE assistant_messages AS m
SET notice_code = codes.code
FROM (VALUES
    ('这次回复用完了允许的推理轮数，以上内容基于已取得的信息，可能不完整；可以缩小问题范围后再问一次。', 'limit_max_steps'),
    ('这次回复用完了允许的工具调用次数，以上内容基于已取得的信息，可能不完整；可以缩小问题范围后再问一次。', 'limit_max_tool_calls'),
    ('这次回复超过了允许的总时长，以上内容基于已取得的信息，可能不完整；可以缩小问题范围后再问一次。', 'limit_max_duration'),
    ('模型的回答在长度上限处被截断，以上内容基于已取得的信息，可能不完整；可以缩小问题范围后再问一次。', 'limit_max_tokens'),
    ('这次回复触到了运行上限，以上内容基于已取得的信息，可能不完整；可以缩小问题范围后再问一次。', 'limit_other')
) AS codes(message, code)
WHERE m.notice = codes.message;

-- +goose Down
ALTER TABLE assistant_messages
    DROP COLUMN notice_code,
    DROP COLUMN error_code,
    DROP COLUMN error_params;
