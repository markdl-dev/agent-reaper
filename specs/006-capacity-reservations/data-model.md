# Queue model

One session ID identifies one request. Waiting requests time out. Held
requests expire or transfer to a unique synthetic process. Only held and
running requests count against disk. A crash means silence: wait for the
deadline or matching process completion. Terminal IDs cannot be reused.
