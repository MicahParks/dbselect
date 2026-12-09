/** Keys says which of a command's arguments are keys: the first, every one, or every other from the first (MSET's). */
type Keys = "first" | "all" | "pairs";

/** RedisCommand is a command of Redis 8 as completion offers it. */
export interface RedisCommand {
  /** name is the command in upper case, a container's subcommand after a space: CLIENT LIST. */
  name: string;
  summary: string;
  keys?: Keys;
}

type Entry = readonly [name: string, summary: string, keys?: Keys];

const strings: Entry[] = [
  ["APPEND", "Appends a string to a key's value", "first"],
  ["DECR", "Decrements a key's integer value by one", "first"],
  ["DECRBY", "Decrements a key's integer value by a number", "first"],
  ["GET", "Returns a key's string value", "first"],
  ["GETDEL", "Returns a key's string value and deletes the key", "first"],
  ["GETEX", "Returns a key's string value and sets its expiration", "first"],
  ["GETRANGE", "Returns a substring of a key's string value", "first"],
  ["GETSET", "Sets a key's string value and returns the old one", "first"],
  ["INCR", "Increments a key's integer value by one", "first"],
  ["INCRBY", "Increments a key's integer value by a number", "first"],
  ["INCRBYFLOAT", "Increments a key's floating-point value by a number", "first"],
  ["LCS", "Finds the longest common substring of two keys' values", "all"],
  ["MGET", "Returns the string values of keys", "all"],
  ["MSET", "Sets the string values of keys", "pairs"],
  ["MSETNX", "Sets the string values of keys when none of them exists", "pairs"],
  ["PSETEX", "Sets a key's value and its expiration in milliseconds", "first"],
  ["SET", "Sets a key's string value, optionally with an expiration", "first"],
  ["SETEX", "Sets a key's value and its expiration in seconds", "first"],
  ["SETNX", "Sets a key's value when the key does not exist", "first"],
  ["SETRANGE", "Overwrites part of a key's string value from an offset", "first"],
  ["STRLEN", "Returns the length of a key's string value", "first"],
  ["BITCOUNT", "Counts the set bits of a key's string value", "first"],
  ["BITFIELD", "Reads and writes integer fields of a key's string value", "first"],
  ["BITFIELD_RO", "Reads integer fields of a key's string value", "first"],
  ["BITOP", "Stores a bitwise operation over keys' values in a key", "all"],
  ["BITPOS", "Finds the first set or clear bit of a key's string value", "first"],
  ["GETBIT", "Returns a bit of a key's string value", "first"],
  ["SETBIT", "Sets or clears a bit of a key's string value", "first"],
];

const hashes: Entry[] = [
  ["HDEL", "Deletes fields from a hash", "first"],
  ["HEXISTS", "Reports whether a field exists in a hash", "first"],
  ["HEXPIRE", "Sets hash fields' expiration in seconds", "first"],
  ["HEXPIREAT", "Sets hash fields' expiration to a Unix time in seconds", "first"],
  ["HEXPIRETIME", "Returns hash fields' expiration as a Unix time in seconds", "first"],
  ["HGET", "Returns a hash field's value", "first"],
  ["HGETALL", "Returns every field and value of a hash", "first"],
  ["HGETDEL", "Returns hash fields' values and deletes the fields", "first"],
  ["HGETEX", "Returns hash fields' values and sets their expiration", "first"],
  ["HINCRBY", "Increments a hash field's integer value by a number", "first"],
  ["HINCRBYFLOAT", "Increments a hash field's floating-point value by a number", "first"],
  ["HKEYS", "Returns every field of a hash", "first"],
  ["HLEN", "Returns the number of fields in a hash", "first"],
  ["HMGET", "Returns the values of hash fields", "first"],
  ["HMSET", "Sets hash fields' values", "first"],
  ["HPERSIST", "Removes hash fields' expiration", "first"],
  ["HPEXPIRE", "Sets hash fields' expiration in milliseconds", "first"],
  ["HPEXPIREAT", "Sets hash fields' expiration to a Unix time in milliseconds", "first"],
  ["HPEXPIRETIME", "Returns hash fields' expiration as a Unix time in milliseconds", "first"],
  ["HPTTL", "Returns hash fields' time to live in milliseconds", "first"],
  ["HRANDFIELD", "Returns random fields of a hash", "first"],
  ["HSCAN", "Iterates over a hash's fields and values", "first"],
  ["HSET", "Sets hash fields' values", "first"],
  ["HSETEX", "Sets hash fields' values and their expiration", "first"],
  ["HSETNX", "Sets a hash field's value when the field does not exist", "first"],
  ["HSTRLEN", "Returns the length of a hash field's value", "first"],
  ["HTTL", "Returns hash fields' time to live in seconds", "first"],
  ["HVALS", "Returns every value of a hash", "first"],
];

const lists: Entry[] = [
  ["BLMOVE", "Moves an element between lists, waiting for one", "all"],
  ["BLMPOP", "Pops elements from the first list that has any, waiting for one", "all"],
  ["BLPOP", "Pops a list's first element, waiting for one", "all"],
  ["BRPOP", "Pops a list's last element, waiting for one", "all"],
  ["BRPOPLPUSH", "Pops a list's last element onto another, waiting for one", "all"],
  ["LINDEX", "Returns a list's element at an index", "first"],
  ["LINSERT", "Inserts an element before or after another in a list", "first"],
  ["LLEN", "Returns the length of a list", "first"],
  ["LMOVE", "Moves an element from one list to another", "all"],
  ["LMPOP", "Pops elements from the first list that has any", "all"],
  ["LPOP", "Removes and returns a list's first elements", "first"],
  ["LPOS", "Returns the indexes of a list's elements equal to a value", "first"],
  ["LPUSH", "Prepends elements to a list", "first"],
  ["LPUSHX", "Prepends elements to a list that exists", "first"],
  ["LRANGE", "Returns a range of a list's elements", "first"],
  ["LREM", "Removes a list's elements equal to a value", "first"],
  ["LSET", "Sets a list's element at an index", "first"],
  ["LTRIM", "Trims a list to a range of its elements", "first"],
  ["RPOP", "Removes and returns a list's last elements", "first"],
  ["RPOPLPUSH", "Pops a list's last element onto another list", "all"],
  ["RPUSH", "Appends elements to a list", "first"],
  ["RPUSHX", "Appends elements to a list that exists", "first"],
];

const sets: Entry[] = [
  ["SADD", "Adds members to a set", "first"],
  ["SCARD", "Returns the number of members in a set", "first"],
  ["SDIFF", "Returns the difference of sets", "all"],
  ["SDIFFSTORE", "Stores the difference of sets in a key", "all"],
  ["SINTER", "Returns the intersection of sets", "all"],
  ["SINTERCARD", "Counts the members in the intersection of sets", "all"],
  ["SINTERSTORE", "Stores the intersection of sets in a key", "all"],
  ["SISMEMBER", "Reports whether a value is a member of a set", "first"],
  ["SMEMBERS", "Returns every member of a set", "first"],
  ["SMISMEMBER", "Reports whether each value is a member of a set", "first"],
  ["SMOVE", "Moves a member from one set to another", "all"],
  ["SPOP", "Removes and returns random members of a set", "first"],
  ["SRANDMEMBER", "Returns random members of a set", "first"],
  ["SREM", "Removes members from a set", "first"],
  ["SSCAN", "Iterates over a set's members", "first"],
  ["SUNION", "Returns the union of sets", "all"],
  ["SUNIONSTORE", "Stores the union of sets in a key", "all"],
];

const sortedSets: Entry[] = [
  ["BZMPOP", "Pops members from the first sorted set that has any, waiting for one", "all"],
  ["BZPOPMAX", "Pops a sorted set's highest-scored member, waiting for one", "all"],
  ["BZPOPMIN", "Pops a sorted set's lowest-scored member, waiting for one", "all"],
  ["ZADD", "Adds members to a sorted set, or updates their scores", "first"],
  ["ZCARD", "Returns the number of members in a sorted set", "first"],
  ["ZCOUNT", "Counts a sorted set's members within a range of scores", "first"],
  ["ZDIFF", "Returns the difference of sorted sets", "all"],
  ["ZDIFFSTORE", "Stores the difference of sorted sets in a key", "all"],
  ["ZINCRBY", "Increments a sorted set member's score", "first"],
  ["ZINTER", "Returns the intersection of sorted sets", "all"],
  ["ZINTERCARD", "Counts the members in the intersection of sorted sets", "all"],
  ["ZINTERSTORE", "Stores the intersection of sorted sets in a key", "all"],
  ["ZLEXCOUNT", "Counts a sorted set's members within a lexicographical range", "first"],
  ["ZMPOP", "Pops members from the first sorted set that has any", "all"],
  ["ZMSCORE", "Returns the scores of a sorted set's members", "first"],
  ["ZPOPMAX", "Removes and returns a sorted set's highest-scored members", "first"],
  ["ZPOPMIN", "Removes and returns a sorted set's lowest-scored members", "first"],
  ["ZRANDMEMBER", "Returns random members of a sorted set", "first"],
  ["ZRANGE", "Returns a range of a sorted set's members", "first"],
  ["ZRANGEBYLEX", "Returns a sorted set's members within a lexicographical range", "first"],
  ["ZRANGEBYSCORE", "Returns a sorted set's members within a range of scores", "first"],
  ["ZRANGESTORE", "Stores a range of a sorted set's members in a key", "all"],
  ["ZRANK", "Returns a member's rank in a sorted set, lowest score first", "first"],
  ["ZREM", "Removes members from a sorted set", "first"],
  ["ZREMRANGEBYLEX", "Removes a sorted set's members within a lexicographical range", "first"],
  ["ZREMRANGEBYRANK", "Removes a sorted set's members within a range of ranks", "first"],
  ["ZREMRANGEBYSCORE", "Removes a sorted set's members within a range of scores", "first"],
  ["ZREVRANGE", "Returns a range of a sorted set's members, highest score first", "first"],
  ["ZREVRANGEBYLEX", "Returns a lexicographical range of a sorted set, in reverse", "first"],
  ["ZREVRANGEBYSCORE", "Returns a range of scores of a sorted set, highest first", "first"],
  ["ZREVRANK", "Returns a member's rank in a sorted set, highest score first", "first"],
  ["ZSCAN", "Iterates over a sorted set's members and scores", "first"],
  ["ZSCORE", "Returns a member's score in a sorted set", "first"],
  ["ZUNION", "Returns the union of sorted sets", "all"],
  ["ZUNIONSTORE", "Stores the union of sorted sets in a key", "all"],
];

const streams: Entry[] = [
  ["XACK", "Acknowledges messages a consumer group read", "first"],
  ["XADD", "Appends a message to a stream", "first"],
  ["XAUTOCLAIM", "Claims a group's pending messages idle for long enough", "first"],
  ["XCLAIM", "Takes over a consumer group's pending messages", "first"],
  ["XDEL", "Deletes messages from a stream", "first"],
  ["XGROUP CREATE", "Creates a consumer group", "first"],
  ["XGROUP CREATECONSUMER", "Creates a consumer in a consumer group", "first"],
  ["XGROUP DELCONSUMER", "Deletes a consumer from a consumer group", "first"],
  ["XGROUP DESTROY", "Destroys a consumer group", "first"],
  ["XGROUP SETID", "Sets the last message a consumer group delivered", "first"],
  ["XINFO CONSUMERS", "Lists the consumers of a consumer group", "first"],
  ["XINFO GROUPS", "Lists a stream's consumer groups", "first"],
  ["XINFO STREAM", "Returns information about a stream", "first"],
  ["XLEN", "Returns the number of messages in a stream", "first"],
  ["XPENDING", "Returns a consumer group's pending messages", "first"],
  ["XRANGE", "Returns a stream's messages within a range of IDs", "first"],
  ["XREAD", "Reads streams' messages after the IDs given", "all"],
  ["XREADGROUP", "Reads streams' messages for a consumer group", "all"],
  ["XREVRANGE", "Returns a stream's messages within a range of IDs, newest first", "first"],
  ["XSETID", "Sets a stream's last ID", "first"],
  ["XTRIM", "Trims a stream's oldest messages", "first"],
  ["PFADD", "Adds elements to a HyperLogLog", "first"],
  ["PFCOUNT", "Returns the approximate count of elements HyperLogLogs saw", "all"],
  ["PFMERGE", "Merges HyperLogLogs into a key", "all"],
  ["GEOADD", "Adds members with a longitude and latitude to a geospatial index", "first"],
  ["GEODIST", "Returns the distance between two members of a geospatial index", "first"],
  ["GEOHASH", "Returns members' positions as geohash strings", "first"],
  ["GEOPOS", "Returns members' longitude and latitude", "first"],
  ["GEOSEARCH", "Finds the members within an area of a geospatial index", "first"],
  ["GEOSEARCHSTORE", "Stores the members within an area of a geospatial index in a key", "all"],
];

const generic: Entry[] = [
  ["COPY", "Copies a key's value to another key", "all"],
  ["DEL", "Deletes keys", "all"],
  ["DUMP", "Returns a key's value serialized", "first"],
  ["EXISTS", "Counts the keys that exist", "all"],
  ["EXPIRE", "Sets a key's expiration in seconds", "first"],
  ["EXPIREAT", "Sets a key's expiration to a Unix time in seconds", "first"],
  ["EXPIRETIME", "Returns a key's expiration as a Unix time in seconds", "first"],
  ["KEYS", "Returns every key a pattern matches, blocking the server meanwhile"],
  ["MOVE", "Moves a key to another database", "first"],
  ["OBJECT ENCODING", "Returns the internal encoding of a key's value", "first"],
  ["OBJECT FREQ", "Returns a key's access frequency under an LFU policy", "first"],
  ["OBJECT IDLETIME", "Returns the seconds since a key was last read or written", "first"],
  ["OBJECT REFCOUNT", "Returns the reference count of a key's value", "first"],
  ["PERSIST", "Removes a key's expiration", "first"],
  ["PEXPIRE", "Sets a key's expiration in milliseconds", "first"],
  ["PEXPIREAT", "Sets a key's expiration to a Unix time in milliseconds", "first"],
  ["PEXPIRETIME", "Returns a key's expiration as a Unix time in milliseconds", "first"],
  ["PTTL", "Returns a key's time to live in milliseconds", "first"],
  ["RANDOMKEY", "Returns a random key of the database"],
  ["RENAME", "Renames a key, replacing any key of the new name", "all"],
  ["RENAMENX", "Renames a key when no key has the new name", "all"],
  ["RESTORE", "Makes a key of a value DUMP serialized", "first"],
  ["SCAN", "Iterates over the database's keys"],
  ["SORT", "Sorts the elements of a list, set, or sorted set", "first"],
  ["SORT_RO", "Sorts the elements of a list, set, or sorted set, storing nothing", "first"],
  ["TOUCH", "Updates keys' last access time", "all"],
  ["TTL", "Returns a key's time to live in seconds", "first"],
  ["TYPE", "Returns the type of a key's value", "first"],
  ["UNLINK", "Deletes keys, freeing their memory in the background", "all"],
  ["WAIT", "Waits for replicas to acknowledge the connection's writes"],
  ["WAITAOF", "Waits for the connection's writes to reach the append-only file"],
  ["PUBLISH", "Posts a message to a channel"],
  ["PUBSUB CHANNELS", "Lists the channels that have subscribers"],
  ["PUBSUB NUMPAT", "Returns the number of pattern subscriptions"],
  ["PUBSUB NUMSUB", "Returns the number of subscribers of channels"],
  ["PUBSUB SHARDCHANNELS", "Lists the shard channels that have subscribers"],
  ["PUBSUB SHARDNUMSUB", "Returns the number of subscribers of shard channels"],
  ["SPUBLISH", "Posts a message to a shard channel"],
];

const transactions: Entry[] = [
  ["DISCARD", "Discards the commands queued since MULTI"],
  ["EXEC", "Runs the commands queued since MULTI"],
  ["MULTI", "Starts a transaction: commands queue until EXEC"],
  ["UNWATCH", "Forgets every key WATCH watched"],
  ["WATCH", "Watches keys, so EXEC runs nothing if one changes", "all"],
  ["EVAL", "Runs a Lua script", "all"],
  ["EVAL_RO", "Runs a read-only Lua script", "all"],
  ["EVALSHA", "Runs a cached Lua script by its SHA1 digest", "all"],
  ["EVALSHA_RO", "Runs a cached read-only Lua script by its SHA1 digest", "all"],
  ["FCALL", "Calls a function", "all"],
  ["FCALL_RO", "Calls a read-only function", "all"],
  ["FUNCTION DELETE", "Deletes a library and its functions"],
  ["FUNCTION DUMP", "Returns every library serialized"],
  ["FUNCTION FLUSH", "Deletes every library"],
  ["FUNCTION KILL", "Stops the function running"],
  ["FUNCTION LIST", "Lists the libraries and their functions"],
  ["FUNCTION LOAD", "Makes a library of functions from its code"],
  ["FUNCTION RESTORE", "Restores the libraries FUNCTION DUMP serialized"],
  ["FUNCTION STATS", "Returns information about the function running"],
  ["SCRIPT EXISTS", "Reports whether scripts are in the cache"],
  ["SCRIPT FLUSH", "Empties the script cache"],
  ["SCRIPT KILL", "Stops the script running"],
  ["SCRIPT LOAD", "Caches a Lua script without running it"],
];

const connection: Entry[] = [
  ["AUTH", "Signs the connection in"],
  ["CLIENT GETNAME", "Returns the connection's name"],
  ["CLIENT ID", "Returns the connection's ID"],
  ["CLIENT INFO", "Returns information about the connection"],
  ["CLIENT KILL", "Closes client connections"],
  ["CLIENT LIST", "Lists the client connections"],
  ["CLIENT NO-EVICT", "Sets whether the connection's client may be evicted"],
  ["CLIENT NO-TOUCH", "Sets whether the connection's commands touch keys"],
  ["CLIENT PAUSE", "Suspends clients' commands for a time"],
  ["CLIENT SETINFO", "Sets the connection's library name and version"],
  ["CLIENT SETNAME", "Names the connection"],
  ["CLIENT UNPAUSE", "Resumes the clients' commands CLIENT PAUSE suspended"],
  ["ECHO", "Returns the message given"],
  ["HELLO", "Picks the protocol, and may sign in and name the connection"],
  ["PING", "Returns PONG, or the message given"],
  ["RESET", "Resets the connection"],
  ["SELECT", "Changes the connection's database"],
];

const server: Entry[] = [
  ["ACL CAT", "Lists the ACL categories, or a category's commands"],
  ["ACL DELUSER", "Deletes ACL users"],
  ["ACL DRYRUN", "Reports whether a user may run a command"],
  ["ACL GENPASS", "Makes a random password"],
  ["ACL GETUSER", "Returns an ACL user's rules"],
  ["ACL LIST", "Lists the ACL users' rules"],
  ["ACL LOAD", "Reloads the ACL users from the ACL file"],
  ["ACL LOG", "Lists the commands ACL refused"],
  ["ACL SAVE", "Saves the ACL users to the ACL file"],
  ["ACL SETUSER", "Makes or changes an ACL user"],
  ["ACL USERS", "Lists the ACL users' names"],
  ["ACL WHOAMI", "Returns the connection's user"],
  ["BGREWRITEAOF", "Rewrites the append-only file in the background"],
  ["BGSAVE", "Saves the dataset to disk in the background"],
  ["COMMAND COUNT", "Returns the number of commands"],
  ["COMMAND DOCS", "Returns commands' documentation"],
  ["COMMAND GETKEYS", "Returns the keys a command names"],
  ["COMMAND INFO", "Returns commands' details"],
  ["COMMAND LIST", "Lists the commands' names"],
  ["CONFIG GET", "Returns configuration parameters' values"],
  ["CONFIG RESETSTAT", "Resets the server's statistics"],
  ["CONFIG REWRITE", "Writes the running configuration to the config file"],
  ["CONFIG SET", "Sets configuration parameters"],
  ["DBSIZE", "Returns the number of keys in the database"],
  ["FLUSHALL", "Deletes every key of every database"],
  ["FLUSHDB", "Deletes every key of the database"],
  ["INFO", "Returns the server's information and statistics"],
  ["LASTSAVE", "Returns the Unix time of the last save to disk"],
  ["LATENCY DOCTOR", "Reports on the server's latency"],
  ["LATENCY HISTORY", "Returns an event's latency samples"],
  ["LATENCY LATEST", "Returns every event's latest latency sample"],
  ["LATENCY RESET", "Resets the latency samples"],
  ["MEMORY DOCTOR", "Reports on the server's memory"],
  ["MEMORY STATS", "Returns the server's memory use"],
  ["MEMORY USAGE", "Returns the bytes a key and its value use", "first"],
  ["MODULE LIST", "Lists the loaded modules"],
  ["MODULE LOAD", "Loads a module"],
  ["MODULE UNLOAD", "Unloads a module"],
  ["REPLICAOF", "Makes the server a replica of another, or a primary"],
  ["ROLE", "Returns the server's role in replication"],
  ["SAVE", "Saves the dataset to disk, blocking the server"],
  ["SHUTDOWN", "Saves the dataset and stops the server"],
  ["SLOWLOG GET", "Returns the slow log's entries"],
  ["SLOWLOG LEN", "Returns the number of entries in the slow log"],
  ["SLOWLOG RESET", "Empties the slow log"],
  ["SWAPDB", "Swaps two databases"],
  ["TIME", "Returns the server's time"],
];

const json: Entry[] = [
  ["JSON.ARRAPPEND", "Appends values to a JSON array", "first"],
  ["JSON.ARRINDEX", "Returns the index of a value in a JSON array", "first"],
  ["JSON.ARRINSERT", "Inserts values into a JSON array at an index", "first"],
  ["JSON.ARRLEN", "Returns the length of a JSON array", "first"],
  ["JSON.ARRPOP", "Removes and returns an element of a JSON array", "first"],
  ["JSON.ARRTRIM", "Trims a JSON array to a range of its elements", "first"],
  ["JSON.CLEAR", "Empties JSON arrays and objects, and zeroes numbers", "first"],
  ["JSON.DEL", "Deletes a value from a JSON document", "first"],
  ["JSON.FORGET", "Deletes a value from a JSON document, as JSON.DEL", "first"],
  ["JSON.GET", "Returns a JSON document's values at paths", "first"],
  ["JSON.MERGE", "Merges a JSON value into a document", "first"],
  ["JSON.MGET", "Returns a path's values from JSON documents", "all"],
  ["JSON.MSET", "Sets values in JSON documents", "all"],
  ["JSON.NUMINCRBY", "Increments a number in a JSON document", "first"],
  ["JSON.NUMMULTBY", "Multiplies a number in a JSON document", "first"],
  ["JSON.OBJKEYS", "Returns the keys of a JSON object", "first"],
  ["JSON.OBJLEN", "Returns the number of keys of a JSON object", "first"],
  ["JSON.RESP", "Returns a JSON value as RESP", "first"],
  ["JSON.SET", "Sets a value in a JSON document", "first"],
  ["JSON.STRAPPEND", "Appends a string to a JSON string", "first"],
  ["JSON.STRLEN", "Returns the length of a JSON string", "first"],
  ["JSON.TOGGLE", "Toggles a JSON boolean", "first"],
  ["JSON.TYPE", "Returns the type of a JSON value", "first"],
];

/** commands are Redis 8's core commands, JSON's among them, each container's subcommands as their own. */
export const commands: RedisCommand[] = [
  ...strings,
  ...hashes,
  ...lists,
  ...sets,
  ...sortedSets,
  ...streams,
  ...generic,
  ...transactions,
  ...connection,
  ...server,
  ...json,
].map(([name, summary, keys]) => ({ name, summary, keys }));

const byName = new Map(commands.map((c) => [c.name, c]));

/** subcommands are each container's, by its name: CLIENT's LIST, KILL, and the rest. */
export const subcommands = new Map<string, RedisCommand[]>();
for (const command of commands) {
  const [container, sub] = command.name.split(" ");
  if (container && sub) {
    subcommands.set(container, [...(subcommands.get(container) ?? []), command]);
  }
}

/** isSubcommand reports a container's subcommand, each in upper case: CONFIG and GET. */
export function isSubcommand(container: string, sub: string): boolean {
  return byName.has(`${container} ${sub}`);
}

/**
 * keyAt reports a command whose word at index, counted from its first, names a key: command and sub are its first
 * two words in upper case. A command not listed, a module's, may name one anywhere.
 */
export function keyAt(command: string, sub: string, index: number): boolean {
  const two = byName.get(`${command} ${sub}`);
  const found = two ?? byName.get(command);
  if (!found) {
    return index >= (subcommands.has(command) ? 2 : 1);
  }
  const first = two ? 2 : 1;
  switch (found.keys) {
    case "first":
      return index === first;
    case "all":
      return index >= first;
    case "pairs":
      return index >= first && (index - first) % 2 === 0;
  }
  return false;
}
