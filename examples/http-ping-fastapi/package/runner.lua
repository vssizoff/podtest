local judge = require('judge.runtime')
local handle = assert(tonumber(judge.container_open('solution/source')))
local expected = 'ping-ok\n'
local offset, matches = 1, true
while true do
  local chunk = judge.stdout_read(handle)
  if chunk == nil then break end
  if expected:sub(offset, offset + #chunk - 1) ~= chunk then matches = false end
  offset = offset + #chunk
end

local status
repeat
  status = judge.container_status(handle)
  if not status then judge.sleep(20) end
until status
judge.container_close(handle)

local ok = status == '0' and matches and offset == #expected + 1
local score = ok and 1000 or 0
judge.test_verdict('http_ping', ok and 'accepted' or 'wrong_answer', score)
judge.problem_score(score)
