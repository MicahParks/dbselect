/*M!999999\- enable the sandbox mode */ 
-- MariaDB dump 10.20-11.8.9-MariaDB, for debian-linux-gnu (x86_64)
--
-- Host: localhost    Database: open_dumps_small
-- ------------------------------------------------------
-- Server version	11.8.9-MariaDB-ubu2404

/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;
/*!40101 SET @OLD_CHARACTER_SET_RESULTS=@@CHARACTER_SET_RESULTS */;
/*!40101 SET @OLD_COLLATION_CONNECTION=@@COLLATION_CONNECTION */;
/*!40101 SET NAMES utf8mb4 */;
/*!40103 SET @OLD_TIME_ZONE=@@TIME_ZONE */;
/*!40103 SET TIME_ZONE='+00:00' */;
/*!40014 SET @OLD_UNIQUE_CHECKS=@@UNIQUE_CHECKS, UNIQUE_CHECKS=0 */;
/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;
/*!40101 SET @OLD_SQL_MODE=@@SQL_MODE, SQL_MODE='NO_AUTO_VALUE_ON_ZERO' */;
/*M!100616 SET @OLD_NOTE_VERBOSITY=@@NOTE_VERBOSITY, NOTE_VERBOSITY=0 */;

--
-- Table structure for table `first`
--

DROP TABLE IF EXISTS `first`;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!40101 SET character_set_client = utf8mb4 */;
CREATE TABLE `first` (
  `id` int(11) NOT NULL,
  `note` text DEFAULT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

--
-- Dumping data for table `first`
--

SET @OLD_AUTOCOMMIT=@@AUTOCOMMIT, @@AUTOCOMMIT=0;
LOCK TABLES `first` WRITE;
/*!40000 ALTER TABLE `first` DISABLE KEYS */;
INSERT INTO `first` VALUES
(1,'a'),
(2,NULL),
(3,'c');
/*!40000 ALTER TABLE `first` ENABLE KEYS */;
UNLOCK TABLES;
COMMIT;
SET AUTOCOMMIT=@OLD_AUTOCOMMIT;

--
-- Table structure for table `middle`
--

DROP TABLE IF EXISTS `middle`;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!40101 SET character_set_client = utf8mb4 */;
CREATE TABLE `middle` (
  `id` int(11) NOT NULL,
  `note` text DEFAULT NULL,
  `amount` decimal(10,2) DEFAULT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

--
-- Dumping data for table `middle`
--

SET @OLD_AUTOCOMMIT=@@AUTOCOMMIT, @@AUTOCOMMIT=0;
LOCK TABLES `middle` WRITE;
/*!40000 ALTER TABLE `middle` DISABLE KEYS */;
INSERT INTO `middle` VALUES
(1,'tab	and \\ slash',1.50),
(2,'it\'s; ),(',NULL),
(3,'',3.10),
(4,'note 4',0.40),
(5,'note 5',0.50),
(6,'note 6',0.60),
(7,'note 7',0.70),
(8,'note 8',0.80),
(9,'note 9',0.90),
(10,'note 10',1.00),
(11,'note 11',1.10),
(12,'note 12',1.20),
(13,'note 13',1.30),
(14,'note 14',1.40),
(15,'note 15',1.50),
(16,'note 16',1.60),
(17,'note 17',1.70),
(18,'note 18',1.80),
(19,'note 19',1.90),
(20,'note 20',2.00),
(21,'note 21',2.10),
(22,'note 22',2.20),
(23,'note 23',2.30),
(24,'note 24',2.40),
(25,'note 25',2.50),
(26,'note 26',2.60),
(27,'note 27',2.70),
(28,'note 28',2.80),
(29,'note 29',2.90),
(30,'note 30',3.00),
(31,'note 31',3.10),
(32,'note 32',3.20),
(33,'note 33',3.30),
(34,'note 34',3.40),
(35,'note 35',3.50),
(36,'note 36',3.60),
(37,'note 37',3.70),
(38,'note 38',3.80),
(39,'note 39',3.90),
(40,'note 40',4.00),
(41,'note 41',4.10),
(42,'note 42',4.20),
(43,'note 43',4.30),
(44,'note 44',4.40),
(45,'note 45',4.50),
(46,'note 46',4.60),
(47,'note 47',4.70),
(48,'note 48',4.80),
(49,'note 49',4.90),
(50,'note 50',5.00),
(51,'note 51',5.10),
(52,'note 52',5.20),
(53,'note 53',5.30),
(54,'note 54',5.40),
(55,'note 55',5.50),
(56,'note 56',5.60),
(57,'note 57',5.70),
(58,'note 58',5.80),
(59,'note 59',5.90),
(60,'note 60',6.00);
/*!40000 ALTER TABLE `middle` ENABLE KEYS */;
UNLOCK TABLES;
COMMIT;
SET AUTOCOMMIT=@OLD_AUTOCOMMIT;

--
-- Temporary table structure for view `some`
--

DROP TABLE IF EXISTS `some`;
/*!50001 DROP VIEW IF EXISTS `some`*/;
SET @saved_cs_client     = @@character_set_client;
SET character_set_client = utf8mb4;
/*!50001 CREATE VIEW `some` AS SELECT
 NULL AS `id` */;
SET character_set_client = @saved_cs_client;

--
-- Table structure for table `the_last`
--

DROP TABLE IF EXISTS `the_last`;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!40101 SET character_set_client = utf8mb4 */;
CREATE TABLE `the_last` (
  `id` int(11) NOT NULL,
  `note` text DEFAULT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

--
-- Dumping data for table `the_last`
--

SET @OLD_AUTOCOMMIT=@@AUTOCOMMIT, @@AUTOCOMMIT=0;
LOCK TABLES `the_last` WRITE;
/*!40000 ALTER TABLE `the_last` DISABLE KEYS */;
INSERT INTO `the_last` VALUES
(1,'x'),
(2,'y');
/*!40000 ALTER TABLE `the_last` ENABLE KEYS */;
UNLOCK TABLES;
COMMIT;
SET AUTOCOMMIT=@OLD_AUTOCOMMIT;

--
-- Final view structure for view `some`
--

/*!50001 DROP VIEW IF EXISTS `some`*/;
/*!50001 SET @saved_cs_client          = @@character_set_client */;
/*!50001 SET @saved_cs_results         = @@character_set_results */;
/*!50001 SET @saved_col_connection     = @@collation_connection */;
/*!50001 SET character_set_client      = utf8mb4 */;
/*!50001 SET character_set_results     = utf8mb4 */;
/*!50001 SET collation_connection      = utf8mb4_uca1400_ai_ci */;
/*!50001 CREATE ALGORITHM=UNDEFINED */
/*!50013 DEFINER=`root`@`localhost` SQL SECURITY DEFINER */
/*!50001 VIEW `some` AS select `first`.`id` AS `id` from `first` where `first`.`note` <> ';' */;
/*!50001 SET character_set_client      = @saved_cs_client */;
/*!50001 SET character_set_results     = @saved_cs_results */;
/*!50001 SET collation_connection      = @saved_col_connection */;
/*!40103 SET TIME_ZONE=@OLD_TIME_ZONE */;

/*!40101 SET SQL_MODE=@OLD_SQL_MODE */;
/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;
/*!40014 SET UNIQUE_CHECKS=@OLD_UNIQUE_CHECKS */;
/*!40101 SET CHARACTER_SET_CLIENT=@OLD_CHARACTER_SET_CLIENT */;
/*!40101 SET CHARACTER_SET_RESULTS=@OLD_CHARACTER_SET_RESULTS */;
/*!40101 SET COLLATION_CONNECTION=@OLD_COLLATION_CONNECTION */;
/*M!100616 SET NOTE_VERBOSITY=@OLD_NOTE_VERBOSITY */;

-- Dump completed on 2026-12-31 17:48:25
